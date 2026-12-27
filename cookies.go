package youtube

import (
	"bufio"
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

const httpOnlyPrefix = "#HttpOnly_"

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
