package search

import (
	"context"
	"net/http"
	"net/http/httptest"
	"testing"
)

func TestIMDbSuggester_ParsesAndCachesTitles(t *testing.T) {
	calls := 0
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls++
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{
			"d": [
				{"l": "Drishyam 2", "q": "feature", "y": 2021},
				{"l": "Drishyam", "q": "feature", "y": 2013},
				{"l": "Drishyam", "q": "feature", "y": 2015}
			]
		}`))
	}))
	defer srv.Close()

	sug := newIMDbSuggester()
	sug.baseURL = srv.URL

	got := sug.SuggestTitles(context.Background(), "dhrishyam", 5)
	if len(got) != 2 {
		t.Fatalf("expected 2 deduplicated IMDb titles, got %d (%v)", len(got), got)
	}
	if got[0] != "Drishyam" {
		t.Errorf("expected closest match 'Drishyam' first, got %q", got[0])
	}

	// Second call must hit bounded cache without another HTTP request
	got2 := sug.SuggestTitles(context.Background(), "dhrishyam", 5)
	if len(got2) != 2 || calls != 1 {
		t.Errorf("expected cached response with calls=1, got calls=%d", calls)
	}
}
