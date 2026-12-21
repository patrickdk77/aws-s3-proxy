package controllers

import (
	"bytes"
	"encoding/json"
	"html"
	"io"
	"net/http"
	"net/url"
	"reflect"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/service/s3"
	"github.com/go-openapi/swag/typeutils"
	"github.com/karlseguin/ccache/v3"
	"github.com/patrickdk77/aws-s3-proxy/internal/config"
	"github.com/patrickdk77/aws-s3-proxy/internal/metrics"
	"github.com/patrickdk77/aws-s3-proxy/internal/service"
)

const (
	htmlContentType    = "text/html; charset=utf-8"
	cacheEntryOverhead = 1024
)

var maxAgeRe = regexp.MustCompile(`max-age=(\d+)`)

var (
	httpCache     *ccache.Cache[cachedResponse]
	cacheOnce     sync.Once
	NewClientFunc = service.NewClient
)

type cachedResponse struct {
	*s3.GetObjectOutput
	Body        []byte
	ContentType string
	Exists      bool
}

func (r cachedResponse) Size() int64 {
	return int64(len(r.Body)) + cacheEntryOverhead
}

type ObjectOutput interface {
	s3.GetObjectOutput | s3.HeadObjectOutput
}

// AwsS3 handles requests for Amazon S3
func AwsS3(w http.ResponseWriter, r *http.Request) {
	c := config.Config

	// Strip the prefix, if it's present.
	path := r.URL.Path
	if len(c.StripPath) > 0 {
		path = strings.TrimPrefix(path, c.StripPath)
	}

	objectOptions := service.S3ObjectOptions{}
	ifMatch := joinValues(r.Header.Values("If-Match"))
	ifNoneMatch := joinValues(r.Header.Values("If-None-Match"))
	// If-Match header
	if !typeutils.IsZero(ifMatch) {
		objectOptions.IfMatch = aws.String(ifMatch)
	}
	// If-Modified-Since header
	if candidate := r.Header.Get("If-Modified-Since"); !typeutils.IsZero(candidate) {
		if ifModifiedSince, err := http.ParseTime(candidate); err == nil {
			objectOptions.IfModifiedSince = &ifModifiedSince
		}
	}
	// If-None-Match header
	if !typeutils.IsZero(ifNoneMatch) {
		objectOptions.IfNoneMatch = aws.String(ifNoneMatch)
	}
	// If-Unmodified-Since header
	if candidate := r.Header.Get("If-Unmodified-Since"); !typeutils.IsZero(candidate) {
		if ifUnmodifiedSince, err := http.ParseTime(candidate); err == nil {
			objectOptions.IfUnmodifiedSince = &ifUnmodifiedSince
		}
	}
	// Range header
	if candidate := r.Header.Get("Range"); !typeutils.IsZero(candidate) &&
		r.Header.Get("If-Range") == "" {
		objectOptions.Range = aws.String(candidate)
	}
	conditional := ifMatch != "" || r.Header.Get("If-Modified-Since") != "" ||
		ifNoneMatch != "" || r.Header.Get("If-Unmodified-Since") != ""

	client := NewClientFunc(r.Context(), aws.String(config.Config.AwsRegion))

	// Replace path with symlink.json
	if end := symlinkEnd(path); end > -1 {
		replaced, err := replacePathWithSymlink(r, client,
			c.S3Bucket, c.S3KeyPrefix+path[:end])
		if err != nil {
			code, message := toHTTPError(err)
			http.Error(w, message, code)
			return
		}
		path = aws.ToString(replaced) + path[end:]
	}

	if c.CacheSize > 0 && c.CacheTTL > 0 {
		cacheOnce.Do(func() {
			httpCache = ccache.New(ccache.Configure[cachedResponse]().MaxSize(c.CacheSize))
		})
	}

	// Ends with / -> listing or index.html
	if strings.HasSuffix(path, "/") {
		if c.DirectoryListing {
			if r.Method != http.MethodGet && r.Method != http.MethodHead {
				http.Error(w, "Method Not Allowed", http.StatusMethodNotAllowed)
				return
			}
			cacheKey := "IndexCache:=" + c.S3KeyPrefix + path
			var item *ccache.Item[cachedResponse]
			if httpCache != nil {
				item = httpCache.Get(cacheKey)
			}
			if item != nil && !item.Expired() {
				val := item.Value()
				if !val.Exists {
					w.Header().Set("Content-Type", val.ContentType)
					_, _ = w.Write(val.Body)
					return
				}
			} else {
				if !c.DirListingCheckIndex || !client.S3exists(r.Context(), c.S3Bucket, c.S3KeyPrefix+path+c.IndexDocument) {
					obj, err := s3listFiles(r, client, c.S3Bucket, c.S3KeyPrefix+path)
					if err != nil {
						if obj.Exists {
							http.Error(w, err.Error(), http.StatusInternalServerError)
						} else {
							code, message := toHTTPError(err)
							http.Error(w, message, code)
						}
						return
					}
					obj.Exists = false
					if httpCache != nil {
						httpCache.Set(cacheKey, obj, c.CacheTTLIndex)
					}
					w.Header().Set("Content-Type", obj.ContentType)
					_, _ = w.Write(obj.Body)
					return
				} else if httpCache != nil {
					obj := cachedResponse{Exists: true}
					httpCache.Set(cacheKey, obj, c.CacheTTLIndex)

				}
			}
		}
		path += c.IndexDocument
	}

	useCache := httpCache != nil && objectOptions.Range == nil && !conditional

	switch r.Method {
	case "GET":
		// Get a S3 object
		var obj *s3.GetObjectOutput
		var err error

		cacheKey := c.S3KeyPrefix + path
		var item *ccache.Item[cachedResponse]
		if useCache {
			item = httpCache.Get(cacheKey)
		}

		if item != nil && !item.Expired() {
			val := item.Value()
			hit := *val.GetObjectOutput
			body := bytes.NewReader(val.Body)
			hit.Body = io.NopCloser(body)
			obj = &hit
		} else {
			obj, err = client.S3get(r.Context(), c.S3Bucket, c.S3KeyPrefix+path, objectOptions)
			metrics.UpdateS3Reads(err, metrics.GetObjectAction, metrics.ProxySource)
			if err != nil {
				code, message := toHTTPError(err)
				key, ok := spaIndex(path, code)
				if !ok {
					writeS3Error(w, err, code, message)
					return
				}
				var ierr error
				obj, ierr = client.S3get(r.Context(),
					c.S3Bucket, key, objectOptions)
				metrics.UpdateS3Reads(ierr, metrics.GetObjectAction, metrics.ProxySource)
				if ierr != nil {
					code, msg := toHTTPError(ierr)
					writeS3Error(w, ierr, code, msg)
					return
				}
			}
			if useCache && err == nil {
				cerr := cacheObject(cacheKey, obj)
				if cerr != nil {
					code, msg := toHTTPError(cerr)
					http.Error(w, msg, code)
					return
				}
			}
		}
		setHeadersFromAwsResponse(w, obj, c.HTTPCacheControl, c.HTTPExpires)
		w.WriteHeader(determineHTTPStatus(obj.ContentRange,
			obj.ContentLength))
		if _, err := io.Copy(w, obj.Body); err != nil {
			panic(http.ErrAbortHandler)
		}
	case "HEAD":
		// Head a S3 object
		var obj interface{}
		var err error

		cacheKey := c.S3KeyPrefix + path
		var item *ccache.Item[cachedResponse]
		if useCache {
			item = httpCache.Get(cacheKey)
		}

		if item != nil && !item.Expired() {
			val := item.Value()
			obj = val.GetObjectOutput
		} else {
			obj, err = client.S3head(r.Context(), c.S3Bucket, c.S3KeyPrefix+path, objectOptions)
			metrics.UpdateS3Reads(err, metrics.HeadObjectAction, metrics.ProxySource)
			if err != nil {
				code, message := toHTTPError(err)
				key, ok := spaIndex(path, code)
				if !ok {
					writeS3Error(w, err, code, message)
					return
				}
				var ierr error
				obj, ierr = client.S3head(r.Context(),
					c.S3Bucket, key, objectOptions)
				metrics.UpdateS3Reads(ierr, metrics.HeadObjectAction, metrics.ProxySource)
				if ierr != nil {
					code, msg := toHTTPError(ierr)
					writeS3Error(w, ierr, code, msg)
					return
				}
			}
		}
		setHeadersFromAwsResponse(w, obj, c.HTTPCacheControl, c.HTTPExpires)
		status := http.StatusOK
		if h, ok := obj.(*s3.HeadObjectOutput); ok {
			status = determineHTTPStatus(h.ContentRange,
				h.ContentLength)
		}
		w.WriteHeader(status)
	default:
		// return method not allowed, 405
		http.Error(w, "Method Not Allowed", http.StatusMethodNotAllowed)
		return
	}
}

func spaIndex(path string, code int) (string, bool) {
	c := config.Config
	if !c.SPA || strings.Contains(path, c.IndexDocument) {
		return "", false
	}
	if code != http.StatusNotFound &&
		code != http.StatusForbidden {
		return "", false
	}
	idx := strings.LastIndex(path, "/")
	return c.S3KeyPrefix + path[:idx+1] + c.IndexDocument, true
}

func cacheObject(key string, obj *s3.GetObjectOutput) error {
	c := config.Config
	cc := strings.ToLower(aws.ToString(obj.CacheControl))
	if aws.ToInt64(obj.ContentLength) > c.CacheMaxFileSize ||
		strings.Contains(cc, "no-store") ||
		strings.Contains(cc, "no-cache") ||
		strings.Contains(cc, "private") {
		return nil
	}
	body, err := io.ReadAll(obj.Body)
	_ = obj.Body.Close()
	if err != nil {
		return err
	}
	obj.Body = io.NopCloser(bytes.NewReader(body))

	ttl := c.CacheTTL
	if m := maxAgeRe.FindStringSubmatch(cc); len(m) == 2 {
		secs, err := strconv.Atoi(m[1])
		d := time.Duration(secs) * time.Second
		if err == nil && d < ttl {
			ttl = d
		}
	}
	headers := &s3.GetObjectOutput{
		CacheControl:       obj.CacheControl,
		ContentDisposition: obj.ContentDisposition,
		ContentEncoding:    obj.ContentEncoding,
		ContentLanguage:    obj.ContentLanguage,
		ContentLength:      obj.ContentLength,
		ContentRange:       obj.ContentRange,
		ContentType:        obj.ContentType,
		ETag:               obj.ETag,
		ExpiresString:      obj.ExpiresString,
		LastModified:       obj.LastModified,
	}
	httpCache.Set(key, cachedResponse{
		GetObjectOutput: headers,
		Body:            body,
	}, ttl)
	return nil
}

func symlinkEnd(path string) int {
	const name = "symlink.json"
	off := 0
	for _, seg := range strings.SplitAfter(path, "/") {
		if strings.TrimSuffix(seg, "/") == name {
			return off + len(name)
		}
		off += len(seg)
	}
	return -1
}

func replacePathWithSymlink(r *http.Request, client service.AWS, bucket, symlinkPath string) (*string, error) {
	obj, err := client.S3get(r.Context(), bucket, symlinkPath, service.S3ObjectOptions{})
	metrics.UpdateS3Reads(err, metrics.GetObjectAction, metrics.ProxySource)
	if err != nil {
		return nil, err
	}
	defer obj.Body.Close()
	link := struct {
		URL string
	}{}
	buf := new(bytes.Buffer)
	if _, err = buf.ReadFrom(obj.Body); err != nil {
		return nil, err
	}
	if err = json.Unmarshal(buf.Bytes(), &link); err != nil {
		return nil, err
	}
	return aws.String(link.URL), nil
}

func setHeadersFromAwsResponse(w http.ResponseWriter, obj interface{}, httpCacheControl, httpExpires string) {
	v := reflect.ValueOf(obj)
	if v.Kind() == reflect.Pointer {
		v = v.Elem()
	}

	// Helper functions to get fields safely via reflection
	getString := func(fieldName string) *string {
		f := v.FieldByName(fieldName)
		if f.IsValid() && !f.IsNil() && f.Type() == reflect.TypeOf((*string)(nil)) {
			return f.Interface().(*string)
		}
		return nil
	}
	getTime := func(fieldName string) *time.Time {
		f := v.FieldByName(fieldName)
		if f.IsValid() && !f.IsNil() && f.Type() == reflect.TypeOf((*time.Time)(nil)) {
			return f.Interface().(*time.Time)
		}
		return nil
	}
	getInt64 := func(fieldName string) *int64 {
		f := v.FieldByName(fieldName)
		if f.IsValid() && !f.IsNil() && f.Type() == reflect.TypeOf((*int64)(nil)) {
			return f.Interface().(*int64)
		}
		return nil
	}

	// Cache-Control
	if len(httpCacheControl) > 0 {
		setStrHeader(w, "Cache-Control", &httpCacheControl)
	} else {
		setStrHeader(w, "Cache-Control", getString("CacheControl"))
	}
	// Expires
	if len(httpExpires) > 0 {
		setStrHeader(w, "Expires", &httpExpires)
	} else {
		// Try ExpiresString first (if it exists in generic object), then Expires
		if s := getString("ExpiresString"); s != nil {
			setStrHeader(w, "Expires", s)
		}
	}
	setStrHeader(w, "Content-Encoding", getString("ContentEncoding"))
	setStrHeader(w, "Content-Language", getString("ContentLanguage"))

	setIntHeader(w, "Content-Length", getInt64("ContentLength"))
	setStrHeader(w, "Content-Range", getString("ContentRange"))

	contentType := getString("ContentType")
	if config.Config.ContentType == "" {
		setStrHeader(w, "Content-Type", contentType)
	} else {
		setStrHeader(w, "Content-Type", &config.Config.ContentType)
	}

	contentDisposition := getString("ContentDisposition")
	if config.Config.ContentDisposition == "" {
		setStrHeader(w, "Content-Disposition", contentDisposition)
	} else {
		setStrHeader(w, "Content-Disposition", &config.Config.ContentDisposition)
	}
	setStrHeader(w, "ETag", getString("ETag"))
	setTimeHeader(w, "Last-Modified", getTime("LastModified"))

	// Location, rewrite to our own
	if len(w.Header().Get("Location")) > 0 {
		l, err := url.Parse(w.Header().Get("Location"))
		if err == nil && strings.Contains(l.Host, config.Config.S3Bucket) {
			w.Header().Set("Location", l.RequestURI())
		}
	}
}

func setStrHeader(w http.ResponseWriter, key string, value *string) {
	if value != nil && len(*value) > 0 {
		w.Header().Add(key, *value)
	}
}

func setIntHeader(w http.ResponseWriter, key string, value *int64) {
	if value != nil && *value >= 0 {
		w.Header().Add(key, strconv.FormatInt(*value, 10))
	}
}

func setTimeHeader(w http.ResponseWriter, key string, value *time.Time) {
	if value != nil && !reflect.DeepEqual(*value, time.Time{}) {
		w.Header().Add(key, value.UTC().Format(http.TimeFormat))
	}
}

func s3listFiles(r *http.Request, client service.AWS, bucket, prefix string) (cachedResponse, error) {
	prefix = strings.TrimPrefix(prefix, "/")

	result, err := client.S3listObjects(r.Context(), bucket, prefix)
	metrics.UpdateS3Reads(err, metrics.ListObjectAction, metrics.ProxySource)
	if err != nil {
		return cachedResponse{}, err
	}
	files := convertToMaps(result, prefix)

	// Output as a HTML
	if strings.EqualFold(config.Config.DirListingFormat, "html") {
		return cachedResponse{
			Body:        []byte(toHTML(files)),
			ContentType: htmlContentType,
		}, nil
	}
	if strings.EqualFold(config.Config.DirListingFormat, "apache") {
		return cachedResponse{
			Body:        []byte(toApache(prefix, files)),
			ContentType: htmlContentType,
		}, nil
	}
	if strings.EqualFold(config.Config.DirListingFormat, "shtml") {
		return cachedResponse{
			Body:        []byte(toSimpleHTML(files)),
			ContentType: htmlContentType,
		}, nil
	}

	// Output as a JSON
	names := make([]string, len(files))
	for i, f := range files {
		names[i] = f.file
	}
	jsonBytes, merr := json.Marshal(names)
	if merr != nil {
		return cachedResponse{Exists: true}, merr
	}
	return cachedResponse{
		Body:        jsonBytes,
		ContentType: "application/json; charset=utf-8",
	}, nil
}

func convertToMaps(s3output *s3.ListObjectsV2Output, prefix string) s3objects {
	var candidates s3objects

	// Prefixes
	for _, obj := range s3output.CommonPrefixes {
		candidate := strings.TrimPrefix(aws.ToString(obj.Prefix), prefix)
		if len(candidate) == 0 {
			continue
		}
		candidates = append(candidates, s3item{candidate, -1, time.Time{}})
	}
	// Contents
	for _, obj := range s3output.Contents {
		candidate := strings.TrimPrefix(aws.ToString(obj.Key), prefix)
		if len(candidate) == 0 {
			continue
		}
		candidates = append(candidates, s3item{candidate, aws.ToInt64(obj.Size), aws.ToTime(obj.LastModified)})
	}
	// Sort
	sort.Sort(candidates)

	return candidates
}

func toHTML(files s3objects) string {
	html := "<!DOCTYPE html><html><head><meta name=\"viewport\" content=\"width=device-width, initial-scale=1\"></head><body><ul>"
	for _, file := range files {
		html += "<li>" + anchor(file.file)
		if !file.updatedAt.IsZero() {
			html += " " + file.updatedAt.Format(time.RFC3339)
		}
		html += "</li>"
	}
	return html + "</ul></body></html>"
}

func toApache(prefix string, files s3objects) string {
	prefix = html.EscapeString(prefix)
	html := "<!DOCTYPE html><html><head><meta name=\"viewport\" content=\"width=device-width, initial-scale=1\"><title>Index of " + prefix + "</title></head>"
	html += "<body><h1>Index of " + prefix + "</h1><pre><table><tr><th>Name</th><th>Last Modified</th><th>Size</th></tr>"
	for _, file := range files {
		html += "<tr><td>" + anchor(file.file) + "</td>"
		if !file.updatedAt.IsZero() {
			html += "<td>" + file.updatedAt.Format(time.RFC3339) + "</td>"
		} else {
			html += "<td>-</td>"
		}
		if file.size >= 0 {
			fsizeMod := ""
			if file.size > 2000 {
				fsizeMod = "k"
				file.size /= 1024
			}
			if file.size > 2000 {
				fsizeMod = "M"
				file.size /= 1024
			}
			if file.size > 2000 {
				fsizeMod = "G"
				file.size /= 1024
			}
			html += "<td>" + strconv.FormatInt(file.size, 10) + fsizeMod + "</td>"
		} else {
			html += "<td>-</td>"
		}
		html += "</tr>"
	}
	return html + "</table><hr></pre></body></html>"
}

func toSimpleHTML(files s3objects) string {

	html := "<!DOCTYPE html><html><body>"
	for _, file := range files {
		html += anchor(file.file) + "<br>"
	}
	return html + "</body></html>"
}

func anchor(name string) string {
	href := (&url.URL{Path: name}).String()
	return `<a href="` + html.EscapeString(href) + `">` +
		html.EscapeString(name) + "</a>"
}

func joinValues(values []string) string {
	kept := values[:0:0]
	for _, v := range values {
		if strings.TrimSpace(v) != "" {
			kept = append(kept, v)
		}
	}
	return strings.Join(kept, ", ")
}
