package cloudprint

import (
	"context"
	"iter"
	"strings"
)

// AllPrinters iterates over printers, starting at opts.Cursor.
func (c *Client) AllPrinters(ctx context.Context, opts ListOptions) iter.Seq2[Printer, error] {
	return all(ctx, opts, c.ListPrinters)
}

// AllAgents iterates over agents in this account.
func (c *Client) AllAgents(ctx context.Context, opts ListOptions) iter.Seq2[Agent, error] {
	return all(ctx, opts, c.ListAgents)
}

// All iterates over print jobs in this account.
func (j PrintJobs) All(ctx context.Context, opts ListOptions) iter.Seq2[PrintJob, error] {
	return all(ctx, opts, j.List)
}

// All iterates over managed accounts, preserving an optional exact customer lookup.
func (m ManagedAccounts) All(ctx context.Context, opts AccountListOptions) iter.Seq2[ManagedAccount, error] {
	// Only this list uses relationship UUIDs instead of opaque cursors.
	start := ListOptions{Limit: opts.Limit, Cursor: opts.Cursor}
	return allByCursor(ctx, start, strings.ToLower, func(ctx context.Context, page ListOptions) (*Page[ManagedAccount], error) {
		return m.List(ctx, AccountListOptions{Limit: page.Limit, Cursor: page.Cursor, ExternalCustomerID: opts.ExternalCustomerID})
	})
}

// AllAgents iterates over computers attached to one managed relationship.
func (m ManagedAccounts) AllAgents(ctx context.Context, relationshipID string, opts ListOptions) iter.Seq2[ManagedAgent, error] {
	return all(ctx, opts, func(ctx context.Context, page ListOptions) (*Page[ManagedAgent], error) {
		return m.ListAgents(ctx, relationshipID, page)
	})
}

// All iterates over invitations for one managed relationship.
func (i Invitations) All(ctx context.Context, opts ListOptions) iter.Seq2[Invitation, error] {
	return all(ctx, opts, i.List)
}

func all[T any](ctx context.Context, start ListOptions, fetch func(context.Context, ListOptions) (*Page[T], error)) iter.Seq2[T, error] {
	return allByCursor(ctx, start, func(cursor string) string { return cursor }, fetch)
}

func allByCursor[T any](ctx context.Context, start ListOptions, key func(string) string, fetch func(context.Context, ListOptions) (*Page[T], error)) iter.Seq2[T, error] {
	return func(yield func(T, error) bool) {
		var zero T
		opts := start
		seen := map[string]bool{key(start.Cursor): true}
		for {
			if err := checkContext(ctx); err != nil {
				yield(zero, err)
				return
			}
			page, err := fetch(ctx, opts)
			if err != nil {
				yield(zero, err)
				return
			}
			// Reject cyclic pages before consumers can act on duplicate items.
			if next := page.NextCursor; next != nil {
				id := key(*next)
				if seen[id] {
					yield(zero, ErrInvalidResponse)
					return
				}
				seen[id] = true
			}
			for _, item := range page.Items {
				if err := ctx.Err(); err != nil {
					yield(zero, err)
					return
				}
				if !yield(item, nil) {
					return
				}
			}
			if page.NextCursor == nil {
				return
			}
			opts.Cursor = *page.NextCursor
		}
	}
}
