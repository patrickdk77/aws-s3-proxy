package config

import (
	"fmt"
	"log"
	"net"
	"net/url"
	"os"
	"strconv"
	"strings"
	"time"

	"github.com/patrickdk77/aws-s3-proxy/internal/logwriter"
)

// Config represents its configurations
var (
	Config          *config
	AccessLog       *log.Logger
	AccessLogWriter *logwriter.Writer
)

func init() {
	Setup()
}

type config struct { // nolint
	AwsRegion            string        // AWS_REGION
	AwsAPIEndpoint       string        // AWS_API_ENDPOINT
	S3Bucket             string        // AWS_S3_BUCKET
	S3KeyPrefix          string        // AWS_S3_KEY_PREFIX
	IndexDocument        string        // INDEX_DOCUMENT
	DirectoryListing     bool          // DIRECTORY_LISTINGS
	DirListingFormat     string        // DIRECTORY_LISTINGS_FORMAT
	DirListingCheckIndex bool          // DIRECTORY_LISTINGS_CHECK_INDEX
	HTTPCacheControl     string        // HTTP_CACHE_CONTROL (max-age=86400, no-cache ...)
	HTTPExpires          string        // HTTP_EXPIRES (Thu, 01 Dec 1994 16:00:00 GMT ...)
	BasicAuthUser        []string      // BASIC_AUTH_USER
	BasicAuthPass        []string      // BASIC_AUTH_PASS
	Port                 string        // APP_PORT
	Host                 string        // APP_HOST
	AccessLog            bool          // ACCESS_LOG
	ForwardedFor         string        // FORWARDED_FOR
	SslCert              string        // SSL_CERT_PATH
	SslKey               string        // SSL_KEY_PATH
	StripPath            string        // STRIP_PATH
	ContentEncoding      bool          // CONTENT_ENCODING
	CorsAllowOrigin      string        // CORS_ALLOW_ORIGIN
	CorsAllowMethods     string        // CORS_ALLOW_METHODS
	CorsAllowHeaders     string        // CORS_ALLOW_HEADERS
	CorsMaxAge           int64         // CORS_MAX_AGE
	HealthCheckPath      string        // HEALTHCHECK_PATH
	MetricsPath          string        // METRICS_PATH
	VersionPath          string        // VERSION_PATH
	AllPagesInDir        bool          // GET_ALL_PAGES_IN_DIR
	MaxIdleConns         int           // MAX_IDLE_CONNECTIONS
	IdleConnTimeout      time.Duration // IDLE_CONNECTION_TIMEOUT
	DisableCompression   bool          // DISABLE_COMPRESSION
	InsecureTLS          bool          // Disables TLS validation on request endpoints.
	JwksURI              string        // JWKS_URI
	JwtSecretKey         string        // JWT_SECRET_KEY
	JwtIssuer            string        // JWT_ISSUER
	JwtAudience          string        // JWT_AUDIENCE
	JwtUserField         string        // JWT_USER_FIELD
	JwtHeader            string        // JWT_HEADER
	SPA                  bool          // SPA
	WhiteListIPRanges    []*net.IPNet  // WHITELIST_IP_RANGES is commma separated list of IP's and IP ranges. Needs parsing.
	ContentType          string        // Override default Content-Type
	ContentDisposition   string        // Override default Content-Disposition
	UsernameHeader       string        // Username Header Cf-Access-Authenticated-User-Email
	SortDateAsc          bool          // Sort by Date Asc
	SortDateDesc         bool          // Sort by Date Desc
	SortFileAsc          bool          // Sort by File Asc
	SortFileDesc         bool          // Sort by File Desc
	SortNumeric          bool          // Sort by Numeric Filenames
	TimeoutRead          time.Duration // Timeout on reads (uploads)
	TimeoutWrite         time.Duration // Timeout on writes (downloads)
	CacheSize            int64         // CACHE_SIZE
	CacheTTL             time.Duration // CACHE_TTL
	CacheTTLIndex        time.Duration // CACHE_TTL_INDEX
	CacheMaxFileSize     int64         // CACHE_MAX_FILE_SIZE
}

// Setup configurations with environment variables
func Setup() {
	region := os.Getenv("AWS_REGION")
	if len(region) == 0 {
		region = os.Getenv("AWS_DEFAULT_REGION")
	}
	port := os.Getenv("APP_PORT")
	if len(port) == 0 {
		port = "80"
	}
	indexDocument := os.Getenv("INDEX_DOCUMENT")
	if len(indexDocument) == 0 {
		indexDocument = "index.html"
	}
	directoryListings := false
	if b, ok := envBool("DIRECTORY_LISTINGS"); ok {
		directoryListings = b
	}
	directoryListingsCheckIndex := false
	if b, ok := envBool("DIRECTORY_LISTINGS_CHECK_INDEX"); ok {
		directoryListingsCheckIndex = b
	}
	accessLog := false
	if b, ok := envBool("ACCESS_LOG"); ok {
		accessLog = b
	}
	contentEncoding := true
	if b, ok := envBool("CONTENT_ENCODING"); ok {
		contentEncoding = b
	}
	corsMaxAge := int64(600)
	if i, ok := envInt("CORS_MAX_AGE", 64); ok {
		corsMaxAge = i
	}
	allPagesInDir := false
	if b, ok := envBool("GET_ALL_PAGES_IN_DIR"); ok {
		allPagesInDir = b
	}
	maxIdleConns := 150
	if b, ok := envInt("MAX_IDLE_CONNECTIONS", 16); ok {
		maxIdleConns = int(b)
	}
	idleConnTimeout := time.Duration(10) * time.Second
	if b, ok := envInt("IDLE_CONNECTION_TIMEOUT", 64); ok {
		idleConnTimeout = time.Duration(b) * time.Second
	}
	disableCompression := true
	if b, ok := envBool("DISABLE_COMPRESSION"); ok {
		disableCompression = b
	}
	insecureTLS := false
	if b, ok := envBool("INSECURE_TLS"); ok {
		insecureTLS = b
	}
	SPA := false
	if b, ok := envBool("SPA"); ok {
		SPA = b
	}
	sortDateDesc := false
	sortDateAsc := false
	sortFileAsc := true
	sortFileDesc := false
	sortNumeric := false
	if s := os.Getenv("SORT"); len(s) > 0 {
		switch s {
		case "datedesc":
			sortDateDesc = true
			sortFileAsc = false
		case "filedesc":
			sortFileDesc = true
			sortFileAsc = false
		case "dateasc":
			sortDateAsc = true
			sortFileAsc = false
		case "numberdesc":
			sortFileDesc = true
			sortFileAsc = false
			sortNumeric = true
		case "numberasc":
			sortNumeric = true
		case "fileasc":
		default:
			log.Print("[config] ignoring unknown SORT")
		}
	}
	timeoutRead := time.Duration(60) * time.Second
	if b, ok := envInt("POST_TIMEOUT", 64); ok {
		timeoutRead = time.Duration(b) * time.Second
	}
	timeoutWrite := time.Duration(600) * time.Second
	if b, ok := envInt("GET_TIMEOUT", 64); ok {
		timeoutWrite = time.Duration(b) * time.Second
	}
	cacheSize := int64(0)
	if b, ok := envInt("CACHE_SIZE", 64); ok {
		cacheSize = b * 1024 * 1024
	}
	cacheTTL := time.Duration(60) * time.Second
	if b, ok := envInt("CACHE_TTL", 64); ok {
		cacheTTL = time.Duration(b) * time.Second
	}
	cacheTTLIndex := time.Duration(60) * time.Second
	if b, ok := envInt("CACHE_TTL_INDEX", 64); ok {
		cacheTTLIndex = time.Duration(b) * time.Second
	}
	cacheMaxFileSize := cacheSize / 4
	if b, ok := envInt("CACHE_MAX_FILE_SIZE", 64); ok {
		cacheMaxFileSize = b * 1024 * 1024
	}

	whiteListIPRanges := []*net.IPNet{}
	var err error
	if whiteListIPRangesStr := os.Getenv("WHITELIST_IP_RANGES"); len(whiteListIPRangesStr) != 0 {
		whiteListIPRangesTemp := strings.Split(whiteListIPRangesStr, ",")
		whiteListIPRanges, err = createIPNets(whiteListIPRangesTemp)
		if err != nil {
			log.Fatalf("%v", err)
		}
	}
	if jwksURI := os.Getenv("JWKS_URI"); len(jwksURI) != 0 {
		if u, perr := url.Parse(jwksURI); perr != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Host == "" {
			log.Fatalf("[config] invalid JWKS_URI: want an http or https URL with a host")
		}
	}
	usernames := []string{}
	username := os.Getenv("BASIC_AUTH_USER")
	if username != "" {
		usernames = strings.Fields(username)
	}
	passwords := []string{}
	password := os.Getenv("BASIC_AUTH_PASS")
	if password != "" {
		passwords = strings.Fields(password)
	}

	Config = &config{
		AwsRegion:            region,
		AwsAPIEndpoint:       os.Getenv("AWS_API_ENDPOINT"),
		S3Bucket:             os.Getenv("AWS_S3_BUCKET"),
		S3KeyPrefix:          os.Getenv("AWS_S3_KEY_PREFIX"),
		IndexDocument:        indexDocument,
		DirectoryListing:     directoryListings,
		DirListingCheckIndex: directoryListingsCheckIndex,
		DirListingFormat:     os.Getenv("DIRECTORY_LISTINGS_FORMAT"),
		HTTPCacheControl:     os.Getenv("HTTP_CACHE_CONTROL"),
		HTTPExpires:          os.Getenv("HTTP_EXPIRES"),
		BasicAuthUser:        usernames,
		BasicAuthPass:        passwords,
		Port:                 port,
		Host:                 os.Getenv("APP_HOST"),
		AccessLog:            accessLog,
		ForwardedFor:         os.Getenv("FORWARDED_FOR"),
		SslCert:              os.Getenv("SSL_CERT_PATH"),
		SslKey:               os.Getenv("SSL_KEY_PATH"),
		StripPath:            os.Getenv("STRIP_PATH"),
		ContentEncoding:      contentEncoding,
		CorsAllowOrigin:      os.Getenv("CORS_ALLOW_ORIGIN"),
		CorsAllowMethods:     os.Getenv("CORS_ALLOW_METHODS"),
		CorsAllowHeaders:     os.Getenv("CORS_ALLOW_HEADERS"),
		CorsMaxAge:           corsMaxAge,
		HealthCheckPath:      os.Getenv("HEALTHCHECK_PATH"),
		MetricsPath:          os.Getenv("METRICS_PATH"),
		VersionPath:          os.Getenv("VERSION_PATH"),
		AllPagesInDir:        allPagesInDir,
		MaxIdleConns:         maxIdleConns,
		IdleConnTimeout:      idleConnTimeout,
		DisableCompression:   disableCompression,
		InsecureTLS:          insecureTLS,
		JwksURI:              os.Getenv("JWKS_URI"),
		JwtSecretKey:         os.Getenv("JWT_SECRET_KEY"),
		JwtIssuer:            os.Getenv("JWT_ISSUER"),
		JwtAudience:          os.Getenv("JWT_AUDIENCE"),
		JwtUserField:         os.Getenv("JWT_USER_FIELD"),
		JwtHeader:            os.Getenv("JWT_HEADER"),
		SPA:                  SPA,
		WhiteListIPRanges:    whiteListIPRanges,
		ContentType:          os.Getenv("CONTENT_TYPE"),
		ContentDisposition:   os.Getenv("CONTENT_DISPOSITION"),
		UsernameHeader:       os.Getenv("USERNAME_HEADER"),
		SortDateAsc:          sortDateAsc,
		SortDateDesc:         sortDateDesc,
		SortFileAsc:          sortFileAsc,
		SortFileDesc:         sortFileDesc,
		SortNumeric:          sortNumeric,
		TimeoutRead:          timeoutRead,
		TimeoutWrite:         timeoutWrite,
		CacheSize:            cacheSize,
		CacheTTL:             cacheTTL,
		CacheTTLIndex:        cacheTTLIndex,
		CacheMaxFileSize:     cacheMaxFileSize,
	}

	// Proxy
	log.Printf("[config] Proxy to %v", Config.S3Bucket)
	log.Printf("[config] AWS Region: %v", Config.AwsRegion)

	// TLS pem files
	if (len(Config.SslCert) > 0) && (len(Config.SslKey) > 0) {
		log.Print("[config] TLS enabled.")
	}
	// Basic authentication
	if (len(Config.BasicAuthUser) > 0) && (len(Config.BasicAuthPass) > 0) {
		log.Printf("[config] Basic authentication: %s", Config.BasicAuthUser)
		users := len(Config.BasicAuthUser)
		passwords := len(Config.BasicAuthPass)
		if users != passwords {
			log.Printf("[config] BASIC_AUTH_USER has %d "+
				"entries but BASIC_AUTH_PASS has %d",
				users, passwords)
		}
	}
	// CORS
	if (len(Config.CorsAllowOrigin) > 0) && (Config.CorsMaxAge > 0) {
		log.Printf("[config] CORS enabled: %s", Config.CorsAllowOrigin)
	}
	// WhiteListIPRanges
	if len(Config.WhiteListIPRanges) > 0 {
		log.Printf("[config] WhiteListIPRanges enabled: %v", Config.WhiteListIPRanges)
	}
	if Config.AccessLog {
		// Written through a non-blocking wrapper rather than
		// straight to os.Stdout. accessLog() is called after the
		// handler has filled the response but before the handler
		// returns, and net/http only flushes to the socket once
		// the handler returns. A blocking write to a full
		// container log pipe would therefore strand an
		// already-written response, leaving the connection
		// accepted but never answered. log.Logger also
		// serializes on a mutex, so one stuck goroutine would
		// hold up every other request reaching the access log.
		AccessLogWriter = logwriter.New(os.Stdout, 0)
		AccessLog = log.New(AccessLogWriter, "", 0)
	}
}

// FlushAccessLog writes any queued access log lines and stops the
// background writer. Call it before exiting.
func FlushAccessLog() {
	if AccessLogWriter != nil {
		_ = AccessLogWriter.Close()
		if n := AccessLogWriter.Dropped(); n > 0 {
			log.Printf("[config] access log dropped %d records in total", n)
		}
	}
}

func envBool(name string) (bool, bool) {
	v := os.Getenv(name)
	if v == "" {
		return false, false
	}
	b, err := strconv.ParseBool(v)
	if err != nil {
		log.Printf("[config] ignoring invalid %s", name)
	}
	return b, err == nil
}

func envInt(name string, bits int) (int64, bool) {
	v := os.Getenv(name)
	if v == "" {
		return 0, false
	}
	i, err := strconv.ParseInt(v, 10, bits)
	if err != nil {
		log.Printf("[config] ignoring invalid %s", name)
	}
	return i, err == nil
}

func createIPNets(src []string) ([]*net.IPNet, error) {
	whiteListIPRanges := make([]*net.IPNet, 0, len(src))
	for _, whiteListIPRange := range src {
		if !strings.Contains(whiteListIPRange, "/") {
			// Make range from single IP
			mask := "/32"
			if strings.Contains(whiteListIPRange, ":") {
				mask = "/128"
			}
			whiteListIPRange += mask
		}
		_, subnet, err := net.ParseCIDR(whiteListIPRange)
		if err != nil {
			return nil, fmt.Errorf("[config] invalid IP range '%s' in WHITELIST_IP_RANGES: %w", whiteListIPRange, err)
		}
		whiteListIPRanges = append(whiteListIPRanges, subnet)
	}
	return whiteListIPRanges, nil
}
