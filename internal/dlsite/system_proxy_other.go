//go:build !darwin

package dlsite

import (
	"net/http"
	"net/url"
)

func systemProxy() (func(*http.Request) (*url.URL, error), error) {
	return nil, nil
}
