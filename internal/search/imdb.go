package search

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"sort"
	"strings"
	"time"
	"unicode"

	"github.com/itsafxal/AutoFilter-Go/internal/cache"
)

const defaultIMDbBaseURL = "https://v3.sg.media-imdb.com/suggestion"

type imdbSuggestResponse struct {
	D []struct {
		L string `json:"l"` // Title
		Q string `json:"q"` // Type (feature, TV series, etc.)
		Y int    `json:"y"` // Release year
	} `json:"d"`
}

type imdbSuggester struct {
	baseURL string
	client  *http.Client
	cache   *cache.Cache[string, []string]
}

func newIMDbSuggester() *imdbSuggester {
	return &imdbSuggester{
		baseURL: defaultIMDbBaseURL,
		client: &http.Client{
			Timeout: 2 * time.Second,
		},
		cache: cache.New[string, []string](2000, 24*time.Hour),
	}
}

// SuggestTitles fetches spelling-corrected movie/series titles from IMDb's public JSON suggestion endpoint.
// Results are sorted by similarity to the input query and bounded-cached for 24h.
func (s *imdbSuggester) SuggestTitles(ctx context.Context, rawQuery string, limit int) []string {
	if s == nil || s.client == nil {
		return nil
	}
	norm := strings.TrimSpace(NormalizeText(rawQuery))
	if len(norm) < 3 {
		return nil
	}
	if limit <= 0 {
		limit = 5
	}

	if cached, ok := s.cache.Get(norm); ok {
		if len(cached) > limit {
			return cached[:limit]
		}
		return cached
	}

	var firstRune rune
	for _, r := range norm {
		if unicode.IsLetter(r) || unicode.IsDigit(r) {
			firstRune = unicode.ToLower(r)
			break
		}
	}
	if firstRune == 0 {
		return nil
	}

	endpoint := fmt.Sprintf("%s/%c/%s.json", strings.TrimRight(s.baseURL, "/"), firstRune, url.PathEscape(norm))
	reqCtx, cancel := context.WithTimeout(ctx, 2*time.Second)
	defer cancel()

	req, err := http.NewRequestWithContext(reqCtx, http.MethodGet, endpoint, nil)
	if err != nil {
		return nil
	}
	req.Header.Set("User-Agent", "Mozilla/5.0 (compatible; AutoFilter-Go/1.0)")
	req.Header.Set("Accept", "application/json")

	resp, err := s.client.Do(req)
	if err != nil {
		// Cache empty negative result briefly? Keep nil so transient errors can recover cleanly.
		return nil
	}
	defer resp.Body.Close()

	if resp.StatusCode != http.StatusOK {
		return nil
	}

	body, err := io.ReadAll(io.LimitReader(resp.Body, 256*1024))
	if err != nil {
		return nil
	}

	var parsed imdbSuggestResponse
	if err := json.Unmarshal(body, &parsed); err != nil {
		return nil
	}

	type scored struct {
		title string
		sim   float64
	}
	seen := make(map[string]bool)
	var items []scored

	for _, entry := range parsed.D {
		title := strings.TrimSpace(entry.L)
		if title == "" {
			continue
		}
		key := strings.ToLower(title)
		if seen[key] {
			continue
		}
		seen[key] = true
		sim := ComputeSimilarity(norm, NormalizeText(title))
		items = append(items, scored{title: title, sim: sim})
	}

	sort.SliceStable(items, func(i, j int) bool {
		return items[i].sim > items[j].sim
	})

	titles := make([]string, 0, len(items))
	for _, it := range items {
		titles = append(titles, it.title)
	}
	s.cache.Set(norm, titles)

	if len(titles) > limit {
		return titles[:limit]
	}
	return titles
}
