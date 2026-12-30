package test

import (
	"fmt"
	"net/http"
	"sync"
	"testing"
)

func Test(t *testing.T) {
	url := "http://localhost:8089/api/v1/1/search/anime?keyword=仙剑"
	var wg sync.WaitGroup
	for range 10 {
		wg.Go(func() {
			resp, err := http.Get(url)
			if err != nil {
				fmt.Println(err)
				return
			}
			defer func() { _ = resp.Body.Close() }()
			fmt.Println(resp.Status)
		})
	}
	wg.Wait()
}
