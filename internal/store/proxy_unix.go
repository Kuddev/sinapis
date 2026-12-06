//go:build !windows

package store

import (
	"net/http"
	"net/url"
)

func systemProxy() (func(*http.Request) (*url.URL, error), error) { return nil, nil }
