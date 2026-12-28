package youtube

import (
	"bufio"
	"crypto/sha1" //nolint:gosec // SAPISIDHASH requires SHA-1 per YouTube protocol.
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/cookiejar"
	"net/url"
	"os"
	"strconv"
	"strings"
	"time"

	"golang.org/x/net/publicsuffix"
)

const (
	httpOnlyPrefix = "#HttpOnly_"
	youtubeOrigin  = "https://www.youtube.com"
)

var youtubeOriginURL = &url.URL{
	Scheme: "https",
	Host:   "www.youtube.com",
	Path:   "/",
}

type tvSession struct {
	loggedIn           bool
	sessionIndex       int
	hasSessionIndex    bool
	userSessionID      string
	delegatedSessionID string
}

type parsedCookie struct {
	host   string
	cookie *http.Cookie
}

func readCookies(path string) (http.CookieJar, error) {
	file, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	defer file.Close()

	return parseCookieJar(file, time.Now())
}

func parseCookieJar(r io.Reader, now time.Time) (http.CookieJar, error) {
	cookies, err := parseCookies(r, now)
	if err != nil {
		return nil, err
	}

	jar, err := cookiejar.New(&cookiejar.Options{
		PublicSuffixList: publicsuffix.List,
	})
	if err != nil {
		return nil, err
	}

	for _, c := range cookies {
		u := &url.URL{
			Scheme: "https",
			Host:   c.host,
			Path:   "/",
		}
		jar.SetCookies(u, []*http.Cookie{c.cookie})
	}

	return jar, nil
}

func parseCookies(r io.Reader, now time.Time) ([]parsedCookie, error) {
	scanner := bufio.NewScanner(r)
	var cookies []parsedCookie
	lineNum := 0

	for scanner.Scan() {
		lineNum++
		line := strings.TrimSuffix(scanner.Text(), "\r")
		if strings.TrimSpace(line) == "" {
			continue
		}

		var httpOnly bool
		if rest, ok := strings.CutPrefix(line, httpOnlyPrefix); ok {
			httpOnly = true
			line = rest
		} else if strings.HasPrefix(strings.TrimSpace(line), "#") {
			continue
		}

		fields := strings.Split(line, "\t")
		if len(fields) != 7 {
			return nil, fmt.Errorf("cookie file line %d: expected 7 fields, got %d", lineNum, len(fields))
		}

		host, ok := normalizeYouTubeHost(fields[0])
		if !ok {
			continue
		}

		includeSubdomains, err := parseCookieBool(fields[1])
		if err != nil {
			return nil, fmt.Errorf("cookie file line %d: invalid include-subdomains flag", lineNum)
		}

		cookiePath := fields[2]
		if cookiePath == "" {
			cookiePath = "/"
		}

		secure, err := parseCookieBool(fields[3])
		if err != nil {
			return nil, fmt.Errorf("cookie file line %d: invalid secure flag", lineNum)
		}

		expiry, err := strconv.ParseInt(fields[4], 10, 64)
		if err != nil {
			return nil, fmt.Errorf("cookie file line %d: invalid expiration timestamp", lineNum)
		}

		name := fields[5]
		value := fields[6]
		if name == "" {
			return nil, fmt.Errorf("cookie file line %d: empty cookie name", lineNum)
		}

		var expires time.Time
		if expiry != 0 {
			exp := time.Unix(expiry, 0)
			if !exp.After(now) {
				continue
			}
			expires = exp
		}

		cookie := &http.Cookie{
			Name:     name,
			Value:    value,
			Path:     cookiePath,
			Expires:  expires,
			Secure:   secure,
			HttpOnly: httpOnly,
		}
		if includeSubdomains {
			cookie.Domain = host
		}

		cookies = append(cookies, parsedCookie{
			host:   host,
			cookie: cookie,
		})
	}

	if err := scanner.Err(); err != nil {
		return nil, err
	}

	if len(cookies) == 0 {
		return nil, errors.New("no valid youtube.com cookies found")
	}

	return cookies, nil
}

func normalizeYouTubeHost(rawDomain string) (string, bool) {
	host := strings.ToLower(strings.TrimPrefix(rawDomain, "."))
	if host == "" || strings.HasPrefix(host, ".") || strings.Contains(host, "..") || strings.ContainsAny(host, " \t/\\") {
		return "", false
	}
	if host == "youtube.com" || strings.HasSuffix(host, ".youtube.com") {
		return host, true
	}
	return "", false
}

func parseCookieBool(s string) (bool, error) {
	switch strings.ToUpper(s) {
	case "TRUE":
		return true, nil
	case "FALSE":
		return false, nil
	default:
		return false, errors.New("invalid boolean")
	}
}

func validateYouTubeLoginJar(jar http.CookieJar) error {
	var hasLoginInfo, hasSAPISID bool
	for _, c := range jar.Cookies(youtubeOriginURL) {
		if c.Value == "" {
			continue
		}
		switch c.Name {
		case "LOGIN_INFO":
			hasLoginInfo = true
		case "SAPISID", "__Secure-1PAPISID", "__Secure-3PAPISID":
			hasSAPISID = true
		}
	}

	switch {
	case !hasLoginInfo && !hasSAPISID:
		return errors.New("cookie file has no YouTube login (missing LOGIN_INFO and SAPISID/__Secure-1PAPISID/__Secure-3PAPISID)")
	case !hasLoginInfo:
		return errors.New("cookie file has no YouTube login (missing LOGIN_INFO)")
	case !hasSAPISID:
		return errors.New("cookie file has no YouTube login (missing SAPISID, __Secure-1PAPISID, or __Secure-3PAPISID)")
	default:
		return nil
	}
}

func getSIDCookies(jar http.CookieJar) (sapisid, sapisid1p, sapisid3p string) {
	if jar == nil {
		return "", "", ""
	}
	for _, c := range jar.Cookies(youtubeOriginURL) {
		if c.Value == "" {
			continue
		}
		switch c.Name {
		case "SAPISID":
			sapisid = c.Value
		case "__Secure-1PAPISID":
			sapisid1p = c.Value
		case "__Secure-3PAPISID":
			sapisid3p = c.Value
		}
	}
	if sapisid == "" {
		sapisid = sapisid3p
	}
	return sapisid, sapisid1p, sapisid3p
}

func makeSIDAuthorization(scheme, sid, origin, userSessionID string, ts int64) string {
	tsStr := strconv.FormatInt(ts, 10)
	var input string
	if userSessionID != "" {
		input = userSessionID + " " + tsStr + " " + sid + " " + origin
	} else {
		input = tsStr + " " + sid + " " + origin
	}
	sum := sha1.Sum([]byte(input)) //nolint:gosec // SAPISIDHASH requires SHA-1 per YouTube protocol.
	hashHex := hex.EncodeToString(sum[:])
	if userSessionID != "" {
		return scheme + " " + tsStr + "_" + hashHex + "_u"
	}
	return scheme + " " + tsStr + "_" + hashHex
}

func sidAuthorizationHeader(jar http.CookieJar, origin, userSessionID string, now time.Time) string {
	sapisid, sapisid1p, sapisid3p := getSIDCookies(jar)
	ts := now.Unix()
	schemes := [3]struct {
		name string
		sid  string
	}{
		{"SAPISIDHASH", sapisid},
		{"SAPISID1PHASH", sapisid1p},
		{"SAPISID3PHASH", sapisid3p},
	}

	var auths []string
	for _, s := range schemes {
		if s.sid != "" {
			auths = append(auths, makeSIDAuthorization(s.name, s.sid, origin, userSessionID, ts))
		}
	}
	return strings.Join(auths, " ")
}

func parseDataSyncID(dataSyncID string) (delegated, user string) {
	if dataSyncID == "" {
		return "", ""
	}
	first, second, _ := strings.Cut(dataSyncID, "||")
	if second != "" {
		return first, second
	}
	return "", first
}

func parseSessionIndex(raw json.RawMessage) (int, bool) {
	if len(raw) == 0 {
		return 0, false
	}
	var n int
	if err := json.Unmarshal(raw, &n); err == nil {
		return n, true
	}
	var s string
	if err := json.Unmarshal(raw, &s); err == nil && s != "" {
		if parsed, err := strconv.Atoi(s); err == nil {
			return parsed, true
		}
	}
	return 0, false
}

func isYouTubeAuthTarget(u *url.URL) bool {
	return u != nil && strings.EqualFold(u.Scheme, "https") && strings.EqualFold(u.Host, "www.youtube.com")
}

func stripAuthHeaders(h http.Header) {
	h.Del("Authorization")
	h.Del("X-Origin")
	h.Del("X-Goog-AuthUser")
	h.Del("X-Goog-PageId")
	h.Del("X-Youtube-Bootstrap-Logged-In")
}

func applyCookieAuthHeaders(h http.Header, jar http.CookieJar, session tvSession, origin string, now time.Time) {
	h.Set("Origin", origin)
	if session.delegatedSessionID != "" {
		h.Set("X-Goog-PageId", session.delegatedSessionID)
	}
	if session.delegatedSessionID != "" || session.hasSessionIndex {
		h.Set("X-Goog-AuthUser", strconv.Itoa(session.sessionIndex))
	}
	if auth := sidAuthorizationHeader(jar, origin, session.userSessionID, now); auth != "" {
		h.Set("Authorization", auth)
		h.Set("X-Origin", origin)
	}
	if session.loggedIn {
		h.Set("X-Youtube-Bootstrap-Logged-In", "true")
	}
}
