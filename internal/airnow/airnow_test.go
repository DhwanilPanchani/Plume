package airnow

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

func TestDayParsesRowsAndMissingMarker(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Query().Get("startDate") != "2021-08-10T00" || r.URL.Query().Get("parameters") != "PM25" {
			t.Errorf("unexpected query %v", r.URL.RawQuery)
		}
		w.Write([]byte(`[{"Latitude":40.7,"Longitude":-122.9,"UTC":"2021-08-10T05:00","Value":12.5,"FullAQSCode":"061050002","SiteName":"Weaverville"},
		                 {"Latitude":40.7,"Longitude":-122.9,"UTC":"2021-08-10T06:00","Value":-999,"FullAQSCode":"061050002","SiteName":"Weaverville"}]`))
	}))
	defer srv.Close()
	rows, _, err := (&Client{BaseURL: srv.URL, Key: "k"}).Day(context.Background(), time.Date(2021, 8, 10, 0, 0, 0, 0, time.UTC))
	if err != nil || len(rows) != 2 {
		t.Fatalf("rows=%v err=%v", rows, err)
	}
	if ts, _ := rows[0].Time(); ts.Hour() != 5 || !rows[0].Valid() || rows[1].Valid() {
		t.Fatalf("bad parse: %+v", rows)
	}
}

func TestErrorsNeverLeakKey(t *testing.T) {
	c := &Client{BaseURL: "http://127.0.0.1:1", Key: "SECRETKEY123", HTTP: &http.Client{Timeout: 200 * time.Millisecond}}
	ctx, cancel := context.WithTimeout(context.Background(), 8*time.Second)
	defer cancel()
	_, _, err := c.Day(ctx, time.Now())
	if err == nil || strings.Contains(err.Error(), "SECRETKEY123") {
		t.Fatalf("error must exist and must not contain the key: %v", err)
	}
}
