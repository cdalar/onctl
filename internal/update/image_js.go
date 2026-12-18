//go:build js

package update

import (
	"context"
	"errors"
	"net/http"
)

// The browser build has no binary to update, and goes without the registry
// client.
var errNoRegistry = errors.New("not available in the browser")

func latestFromImage(context.Context, *http.Client, string) (string, error) {
	return "", errNoRegistry
}

func binaryFromImage(context.Context, *http.Client, string, string) ([]byte, error) {
	return nil, errNoRegistry
}

func edgeFromImage(context.Context, *http.Client, string) (string, error) {
	return "", errNoRegistry
}
