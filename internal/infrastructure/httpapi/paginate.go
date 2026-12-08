package httpapi

import (
	"encoding/base64"
	"net/url"
	"strconv"

	"github.com/ricofehr/cloud-in-k8s/internal/domain/apierror"
)

const (
	defaultPageSize = 100
	maxPageSize     = 1000
	pageTokenPrefix = "offset:"
)

// Paginate returns the page of items selected by the pageSize and pageToken query parameters,
// and the token of the next page when one remains. Items must come in a stable order.
func Paginate[T any](items []T, query url.Values) (page []T, nextPageToken string, err error) {
	return PaginateBy(items, query, "pageSize")
}

// PaginateBy is Paginate for the APIs that name the page size parameter differently.
func PaginateBy[T any](items []T, query url.Values, sizeParameter string) (page []T, nextPageToken string, err error) {
	size := defaultPageSize
	if raw := query.Get(sizeParameter); raw != "" {
		size, err = strconv.Atoi(raw)
		if err != nil || size < 0 {
			return nil, "", apierror.New(apierror.InvalidArgument, "invalid %s %q", sizeParameter, raw)
		}
		if size == 0 {
			size = defaultPageSize
		}
	}
	size = min(size, maxPageSize)

	offset := 0
	if token := query.Get("pageToken"); token != "" {
		offset, err = decodePageToken(token)
		if err != nil || offset > len(items) {
			return nil, "", apierror.New(apierror.InvalidArgument, "invalid pageToken")
		}
	}
	end := min(offset+size, len(items))
	if end < len(items) {
		nextPageToken = base64.RawURLEncoding.EncodeToString([]byte(pageTokenPrefix + strconv.Itoa(end)))
	}
	return items[offset:end], nextPageToken, nil
}

func decodePageToken(token string) (int, error) {
	raw, err := base64.RawURLEncoding.DecodeString(token)
	if err != nil {
		return 0, err
	}
	if len(raw) <= len(pageTokenPrefix) || string(raw[:len(pageTokenPrefix)]) != pageTokenPrefix {
		return 0, strconv.ErrSyntax
	}
	offset, err := strconv.Atoi(string(raw[len(pageTokenPrefix):]))
	if err != nil || offset < 0 {
		return 0, strconv.ErrSyntax
	}
	return offset, nil
}
