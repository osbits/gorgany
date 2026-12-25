package http

import (
	"net/http"
)

type CookieManager struct {
	writer  http.ResponseWriter
	request *http.Request
}

func NewCookieManager(writer http.ResponseWriter, r *http.Request) *CookieManager {
	return &CookieManager{
		writer:  writer,
		request: r,
	}
}

func (thiz *CookieManager) SetCookie(cookie *http.Cookie) {
	http.SetCookie(thiz.writer, cookie)
}

// BeforeHeaders has f called just before the headers of the response are sent, which may take cookies
// back then. A writer that is not the one of the framework's router may not support it, and f is
// not called.
func (thiz *CookieManager) BeforeHeaders(f func(header http.Header)) {
	if writer, ok := thiz.writer.(interface{ BeforeHeaders(func(http.Header)) }); ok {
		writer.BeforeHeaders(f)
	}
}

func (thiz *CookieManager) GetCookie(key string) *http.Cookie {
	cookie, err := thiz.request.Cookie(key)
	if err != nil {
		return nil
	}
	return cookie
}

func (thiz *CookieManager) GetCookies() []*http.Cookie {
	return thiz.request.Cookies()
}
