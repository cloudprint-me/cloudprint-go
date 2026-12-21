package cloudprint

import (
	"context"
	"encoding/json"
	"fmt"
	"net/url"
	"strconv"
	"strings"
)

// ListOptions selects a page. A zero limit requests the endpoint default.
// Pass the preceding page's cursor unchanged.
type ListOptions struct {
	Limit  int
	Cursor string
}

// Page contains a single page of results. A nil NextCursor ends the list.
type Page[T any] struct {
	Items      []T
	NextCursor *string
}

func list[T interface{ valid() bool }](ctx context.Context, e endpoint, r request, field string, opts ListOptions) (*Page[T], error) {
	if opts.Limit != 0 && (opts.Limit < minPageSize || opts.Limit > maxPageSize) {
		return nil, invalid(fmt.Sprintf("limit must be between %d and %d or omitted", minPageSize, maxPageSize))
	}
	if r.query == nil {
		r.query = url.Values{}
	}
	if opts.Limit != 0 {
		r.query.Set("limit", strconv.Itoa(opts.Limit))
	}
	if opts.Cursor != "" {
		r.query.Set("cursor", opts.Cursor)
	}
	var body map[string]json.RawMessage
	if err := e.do(ctx, r, &body); err != nil {
		return nil, err
	}
	var page Page[T]
	if json.Unmarshal(body[field], &page.Items) != nil || page.Items == nil || json.Unmarshal(body["next_cursor"], &page.NextCursor) != nil {
		return nil, ErrInvalidResponse
	}
	if p := page.NextCursor; p != nil && (strings.TrimSpace(*p) == "" || *p == opts.Cursor) {
		return nil, ErrInvalidResponse
	}
	for _, item := range page.Items {
		if !item.valid() {
			return nil, ErrInvalidResponse
		}
	}
	return &page, nil
}
