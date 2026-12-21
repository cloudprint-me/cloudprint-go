package cloudprint_test

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"slices"
	"strings"
	"testing"

	cp "github.com/cloudprint-me/cloudprint-go"
)

func TestLazyPages(t *testing.T) {
	var cursors []string
	client := must(cp.NewClientWithToken("token", options(func(r *http.Request) (*http.Response, error) {
		q := r.URL.Query()
		if q.Get("limit") != "2" {
			t.Fatal("lost page size")
		}
		cursor := q.Get("cursor")
		cursors = append(cursors, cursor)
		switch cursor {
		case "start":
			return response(200, `{"agents":[],"next_cursor":"a/+ ="}`), nil
		case "a/+ =":
			return response(200, fmt.Sprintf(`{"agents":[{"agent_id":%q,"status":"online"},{"agent_id":%q,"status":"offline"}],"next_cursor":"last"}`, agentID, printerID)), nil
		case "last":
			return response(200, `{"agents":[],"next_cursor":null}`), nil
		default:
			t.Fatal("wrong cursor")
			return nil, nil
		}
	})))
	seq := client.AllAgents(t.Context(), cp.ListOptions{Cursor: "start", Limit: 2})
	if len(cursors) != 0 {
		t.Fatal("iterator fetched eagerly")
	}
	if first(t, seq).ID != agentID || len(cursors) != 2 {
		t.Fatal("iterator prefetched past break")
	}
	var ids []string
	for agent, err := range seq {
		if err != nil {
			t.Fatal(err)
		}
		ids = append(ids, agent.ID)
	}
	if !slices.Equal(ids, []string{agentID, printerID}) || !slices.Equal(cursors, []string{"start", "a/+ =", "start", "a/+ =", "last"}) {
		t.Fatalf("items %v cursors %v", ids, cursors)
	}
}

func TestManagedCursorCycleIgnoresUUIDCase(t *testing.T) {
	key, _ := keyPair()
	var calls int
	app := must(cp.NewApplication("app", keyID, key, options(func(r *http.Request) (*http.Response, error) {
		calls++
		cursor := r.URL.Query().Get("cursor")
		if calls > 2 {
			t.Fatal("retrieved an already visited page")
		}
		if calls == 1 && cursor != strings.ToUpper(relationshipID) || calls == 2 && cursor != strings.ToUpper(agentID) {
			t.Error("changed the cursor on the wire")
		}
		next := relationshipID
		if strings.EqualFold(cursor, relationshipID) {
			next = strings.ToUpper(agentID)
		}
		return response(200, fmt.Sprintf(`{"data":[{"relationship_id":%q,"cloudprint_account_id":%q,"status":"active","external_customer_id":"shop","health":{}}],"next_cursor":%q}`, next, accountID, next)), nil
	})))
	var items int
	var failure error
	for _, err := range app.ManagedAccounts().All(t.Context(), cp.AccountListOptions{Cursor: strings.ToUpper(relationshipID)}) {
		if err != nil {
			failure = err
			break
		}
		items++
	}
	if items != 1 || !errors.Is(failure, cp.ErrInvalidResponse) {
		t.Fatalf("items=%d err=%v", items, failure)
	}
}

func TestIteratorStopsOnFailure(t *testing.T) {
	for _, tc := range []struct {
		name                       string
		cancelBefore, cancelDuring bool
		status                     int
		want                       error
		calls, items               int
	}{
		{"before", true, false, 200, context.Canceled, 0, 0},
		{"within page", false, true, 200, context.Canceled, 1, 1},
		{"cycle", false, false, 200, cp.ErrInvalidResponse, 2, 2},
		{"unauthorized", false, false, 401, nil, 1, 0},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ctx, cancel := context.WithCancel(t.Context())
			defer cancel()
			calls := 0
			c := must(cp.NewClientWithToken("test", options(func(r *http.Request) (*http.Response, error) {
				calls++
				if calls > tc.calls {
					t.Fatal("unnecessary page request")
				}
				next := "second"
				if calls == 2 {
					next = "first"
				}
				return response(tc.status, fmt.Sprintf(`{"print_jobs":[%s,%s],"next_cursor":%q}`, jobJSON, jobJSON, next)), nil
			})))
			if tc.cancelBefore {
				cancel()
			}
			var failures, items int
			for _, err := range c.PrintJobs().All(ctx, cp.ListOptions{Cursor: "first"}) {
				if err != nil {
					failures++
					var apiErr *cp.APIError
					if tc.want != nil && !errors.Is(err, tc.want) || tc.want == nil && (!errors.As(err, &apiErr) || apiErr.StatusCode != 401) {
						t.Fatal(err)
					}
					continue
				}
				items++
				if tc.cancelDuring {
					cancel()
				}
			}
			if failures != 1 || calls != tc.calls || items != tc.items {
				t.Fatalf("calls=%d failures=%d items=%d", calls, failures, items)
			}
		})
	}
}

func TestMissingContext(t *testing.T) {
	c := must(cp.NewClientWithToken("test", options(func(*http.Request) (*http.Response, error) {
		t.Fatal("sent a request without a context")
		return nil, nil
	})))
	var ctx context.Context
	var failure error
	for _, err := range c.AllPrinters(ctx, cp.ListOptions{}) {
		failure = err
	}
	if !errors.Is(failure, cp.ErrInvalidArgument) {
		t.Fatal(failure)
	}
}
