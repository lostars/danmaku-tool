package danmaku

import (
	"context"
	"sync"
)

// FetchSegments concurrently fetches danmaku across items using a bounded worker pool.
// It stops dispatching immediately when ctx is canceled and never leaks goroutines.
func FetchSegments[T any](
	ctx context.Context,
	maxWorkers int,
	items []T,
	fn func(ctx context.Context, item T) ([]*StandardDanmaku, error),
	onErr func(item T, err error),
) []*StandardDanmaku {
	if len(items) == 0 {
		return nil
	}
	if maxWorkers <= 0 {
		maxWorkers = defaultMaxWorker
	}
	workers := min(maxWorkers, len(items))

	tasks := make(chan T, workers)
	results := make(chan []*StandardDanmaku, workers)

	var wg sync.WaitGroup
	wg.Add(workers)
	for range workers {
		go func() {
			defer wg.Done()
			for item := range tasks {
				if ctx.Err() != nil {
					return
				}
				data, err := fn(ctx, item)
				if err != nil {
					if onErr != nil && ctx.Err() == nil {
						onErr(item, err)
					}
					continue
				}
				if len(data) == 0 {
					continue
				}
				select {
				case results <- data:
				case <-ctx.Done():
					return
				}
			}
		}()
	}

	go func() {
		defer close(tasks)
		for _, item := range items {
			select {
			case tasks <- item:
			case <-ctx.Done():
				return
			}
		}
	}()

	go func() {
		wg.Wait()
		close(results)
	}()

	var merged []*StandardDanmaku
	for batch := range results {
		merged = append(merged, batch...)
	}
	return merged
}
