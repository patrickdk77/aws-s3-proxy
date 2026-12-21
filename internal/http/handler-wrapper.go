package http

import (
	"crypto/subtle"
	"errors"
	"net"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/golang-jwt/jwt/v5"
	"github.com/patrickdk77/aws-s3-proxy/internal/config"
	"github.com/patrickdk77/aws-s3-proxy/internal/service"
)

const preflightHeader = "Access-Control-Request-Method"

type ReqInfo struct {
	stime     time.Time
	method    string
	proto     string
	uri       string
	ip        string
	port      string
	status    int
	size      int64
	referer   string
	userAgent string
	user      string
	host      string
}

// WrapHandler wraps every handlers
func WrapHandler(handler func(w http.ResponseWriter, r *http.Request)) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		c := config.Config

		addr := getIP(r)
		rawIP, rawPort, _ := net.SplitHostPort(r.RemoteAddr)
		clientIP, clientPort, err := net.SplitHostPort(addr)
		if err != nil {
			clientIP, clientPort, err = net.SplitHostPort(addr)
			if err != nil {
				clientIP, clientPort, err = net.SplitHostPort(net.JoinHostPort(addr, rawPort))
				if err != nil {
					clientIP = rawIP
					clientPort = rawPort
				}
			}
		}

		ri := &ReqInfo{
			stime:     time.Now(),
			method:    r.Method,
			uri:       r.URL.String(),
			proto:     r.Proto,
			ip:        clientIP,
			port:      clientPort,
			size:      0,
			status:    0,
			referer:   r.Header.Get("Referer"),
			userAgent: r.Header.Get("User-Agent"),
			host:      r.Host,
			user:      "-",
		}

		// WhiteListIPs
		if len(c.WhiteListIPRanges) > 0 {
			found := false
			for _, whiteListIPRange := range c.WhiteListIPRanges {
				ip := net.ParseIP(clientIP)
				found = whiteListIPRange.Contains(ip)
				if found {
					break
				}
			}
			if !found {
				http.Error(w, http.StatusText(http.StatusUnauthorized), http.StatusUnauthorized)
				ri.status = http.StatusUnauthorized
				accessLog(ri)
				return
			}
		}

		// CORS
		if (len(c.CorsAllowOrigin) > 0) &&
			(len(c.CorsAllowMethods) > 0) &&
			(len(c.CorsAllowHeaders) > 0) &&
			(c.CorsMaxAge > 0) {
			w.Header().Set("Access-Control-Allow-Origin", c.CorsAllowOrigin)
			w.Header().Set("Access-Control-Allow-Methods", c.CorsAllowMethods)
			w.Header().Set("Access-Control-Allow-Headers", c.CorsAllowHeaders)
			w.Header().Set("Access-Control-Max-Age", strconv.FormatInt(c.CorsMaxAge, 10))
			if r.Method == http.MethodOptions &&
				r.Header.Get(preflightHeader) != "" {
				w.WriteHeader(http.StatusNoContent)
				ri.status = http.StatusNoContent
				accessLog(ri)
				return
			}
		}
		if len(c.UsernameHeader) > 0 && len(r.Header.Get(c.UsernameHeader)) > 0 {
			ri.user = r.Header.Get(c.UsernameHeader)
		}
		// BasicAuth
		if (len(c.BasicAuthUser) > 0) && (len(c.BasicAuthPass) > 0) &&
			!auth(r, c.BasicAuthUser, c.BasicAuthPass, ri) {
			w.Header().Set("WWW-Authenticate", `Basic realm="REALM"`)
			http.Error(w, http.StatusText(http.StatusUnauthorized), http.StatusUnauthorized)
			ri.status = http.StatusUnauthorized
			accessLog(ri)
			return
		}
		// Auth with JWT
		if (len(c.JwtUserField) > 0 || len(c.JwtSecretKey) > 0 || len(c.JwksURI) > 0) && !isValidJwt(r, ri) {
			w.Header().Set("WWW-Authenticate", `Bearer realm="REALM"`)
			http.Error(w, http.StatusText(http.StatusUnauthorized), http.StatusUnauthorized)
			ri.status = http.StatusUnauthorized
			accessLog(ri)
			return
		}
		// Content-Encoding
		encoding := ""
		if c.ContentEncoding {
			w.Header().Add("Vary", "Accept-Encoding")
			accept, _ := header(r, "Accept-Encoding")
			encoding = pickEncoding(accept)
		}
		// Handle HTTP requests
		writer := &custom{Writer: w, ResponseWriter: w,
			status: http.StatusOK, encoding: encoding}
		defer func() {
			if rec := recover(); rec != nil {
				if err, ok := rec.(error); ok && errors.Is(err, http.ErrAbortHandler) {
					ri.status = writer.status
					ri.size = writer.Written
					accessLog(ri)
				}
				panic(rec)
			}
		}()
		handler(writer, r)
		_ = writer.Close()

		ri.status = writer.status
		ri.size = writer.Written
		accessLog(ri)
	})
}

// getIP gets a requests IP address by reading off the forwarded-for
// header (for proxies) and falls back to use the remote address.
func getIP(r *http.Request) string {
	retIP := r.RemoteAddr
	if len(config.Config.ForwardedFor) > 0 {
		values := r.Header.Values(config.Config.ForwardedFor)
		list := strings.Split(strings.Join(values, ","), ",")
		for i := len(list) - 1; i >= 0; i-- {
			address := strings.TrimSpace(list[i])
			if address != "" {
				return address
			}
		}
	}
	return retIP
}

func auth(r *http.Request, authUser, authPass []string, ri *ReqInfo) bool {
	if username, password, ok := r.BasicAuth(); ok {
		n := min(len(authUser), len(authPass))
		for i := 0; i < n; i++ {
			u := subtle.ConstantTimeCompare(
				[]byte(username), []byte(authUser[i]))
			p := subtle.ConstantTimeCompare(
				[]byte(password), []byte(authPass[i]))
			if u&p == 1 {
				ri.user = authUser[i]
				return true
			}
		}
	}
	return false
}

func header(r *http.Request, key string) (string, bool) {
	if r.Header == nil {
		return "", false
	}
	if candidate := r.Header[key]; len(candidate) > 0 {
		return candidate[0], true
	}
	return "", false
}

func pickEncoding(accept string) string {
	offered := map[string]bool{}
	for _, part := range splitCsvLine(accept) {
		name, params, _ := strings.Cut(part, ";")
		name = strings.ToLower(strings.TrimSpace(name))
		offered[name] = offered[name] || acceptable(params)
	}
	for _, e := range []string{"zstd", "gzip", "deflate"} {
		if offered[e] {
			return e
		}
	}
	return ""
}

func acceptable(params string) bool {
	for _, p := range strings.Split(params, ";") {
		k, v, _ := strings.Cut(strings.TrimSpace(p), "=")
		if strings.EqualFold(strings.TrimSpace(k), "q") {
			v = strings.TrimSpace(v)
			q, err := strconv.ParseFloat(v, 64)
			return err == nil && q > 0
		}
	}
	return true
}

func splitCsvLine(data string) []string {
	splitted := strings.Split(data, ",")
	parsed := make([]string, len(splitted))
	for i, val := range splitted {
		parsed[i] = strings.TrimSpace(val)
	}
	return parsed
}

func secretKeyKeyfunc(t *jwt.Token) (interface{}, error) {
	secretKey := config.Config.JwtSecretKey
	return []byte(secretKey), nil
}

func isValidJwt(r *http.Request, ri *ReqInfo) bool {
	value := len(config.Config.JwtSecretKey) == 0 && len(config.Config.JwksURI) == 0
	reqToken := r.Header.Get("Authorization")
	if len(config.Config.JwtHeader) > 0 {
		reqToken = r.Header.Get(config.Config.JwtHeader)
	} else {
		scheme, rest, found := strings.Cut(reqToken, " ")
		if !found || !strings.EqualFold(scheme, "Bearer") {
			return value
		}
		reqToken = strings.TrimSpace(rest)
	}
	if len(reqToken) < 1 {
		return value
	}
	var keyfunc jwt.Keyfunc = secretKeyKeyfunc
	if len(config.Config.JwksURI) > 0 {
		jwks, jwksErr := service.JwksKeyfunc()
		if jwksErr != nil {
			return false
		}
		keyfunc = jwks.Keyfunc
	}
	jwtOptions := []jwt.ParserOption{jwt.WithIssuedAt()}
	if len(config.Config.JwtIssuer) > 0 {
		jwtOptions = append(jwtOptions, jwt.WithIssuer(config.Config.JwtIssuer))
	}
	if len(config.Config.JwtAudience) > 0 {
		jwtOptions = append(jwtOptions, jwt.WithAudience(config.Config.JwtAudience))
	}
	token, err := jwt.Parse(reqToken, keyfunc, jwtOptions...)
	if token == nil {
		return value
	}
	claims, _ := token.Claims.(jwt.MapClaims)
	if len(config.Config.JwtUserField) > 0 && (value || (err == nil && token.Valid)) {
		if user, ok := claims[config.Config.JwtUserField].(string); ok {
			ri.user = user
		}
	}
	if value {
		return true
	}
	if err != nil {
		return false
	}
	return token.Valid
}

func accessLog(ri *ReqInfo) {
	if config.Config.AccessLog && config.Config.HealthCheckPath != ri.uri {
		if ri.referer == "" {
			ri.referer = "-"
		}
		if ri.userAgent == "" {
			ri.userAgent = "-"
		}
		if ri.host == "" {
			ri.host = "-"
		}
		config.AccessLog.Printf("%s %s - %s [%s] \"%s %s %s\" %d %d \"%s\" \"%s\" %.3f",
			logSafe(ri.host), logSafe(ri.ip), logSafe(ri.user),
			ri.stime.Format("2006-01-02 15:04:05 -0700"),
			logSafe(ri.method), logSafe(ri.uri), logSafe(ri.proto),
			ri.status, ri.size, logSafe(ri.referer), logSafe(ri.userAgent),
			time.Since(ri.stime).Seconds())
	}
}

func logSafe(s string) string {
	q := strconv.Quote(s)
	return q[1 : len(q)-1]
}
