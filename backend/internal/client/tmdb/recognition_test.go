package tmdb

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"
)

func TestAlternativeNamesAndClassificationFacts(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Query().Get("append_to_response") == "alternative_titles,translations" {
			w.Write([]byte(`{"id":42,"alternative_titles":{"titles":[{"title":" 别名一 "},{"title":" "}],"results":[{"title":"别名一"},{"title":"别名二"}]},"translations":{"translations":[` +
				strings.Repeat(`{"data":{"name":"别名二","title":" "}},`, 55) +
				`{"data":{"name":"Translated name","title":"Translated title"}},{"iso_3166_1":"TW","data":{"name":" 賈斯汀 "}}]}}`))
			return
		}
		w.Write([]byte(`{"id":42,"name":"作品","original_language":"ja","origin_country":["JP"],"genres":[{"id":16,"name":"Animation"}]}`))
	}))
	defer server.Close()
	c := New("key")
	c.base = server.URL
	names, err := c.AlternativeNames(context.Background(), "tv", 42)
	if err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(names, []string{"别名一", "别名二", "Translated name", "Translated title", "賈斯汀"}) {
		t.Fatalf("别名和译名应去空、去重并保留顺序: %q", names)
	}
	detail, err := c.Details(context.Background(), "tv", 42)
	if err != nil || detail.OriginalLanguage != "ja" || !slices.Equal(detail.OriginCountryCodes, []string{"JP"}) {
		t.Fatal(detail, err)
	}
	if _, err = c.AlternativeNames(context.Background(), "person", 42); !errors.Is(err, ErrInput) {
		t.Fatal(err)
	}
	if _, err = c.AlternativeNames(context.Background(), "tv", 43); !errors.Is(err, ErrInput) {
		t.Fatal("mismatched identity accepted", err)
	}
}
