package oxide

import (
	"context"
	"iter"
)

// Page holds a single page of paginated Oxide API results.
type Page[T any] struct {
	Items    []T     `json:"items"`
	NextPage *string `json:"next_page,omitzero"`
}

func paginate[T any](ctx context.Context, fetch func(ctx context.Context, pageToken *string) (*Page[T], error)) iter.Seq2[T, error] {
	return func(yield func(T, error) bool) {
		var zero T
		var token *string
		for {
			page, err := fetch(ctx, token)
			if err != nil {
				yield(zero, err)
				return
			}
			for _, item := range page.Items {
				if !yield(item, nil) {
					return
				}
			}
			if page.NextPage == nil || *page.NextPage == "" {
				return
			}
			token = page.NextPage
		}
	}
}
