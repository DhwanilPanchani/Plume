// Package airnow fetches hourly PM2.5 from the EPA AirNow API (bbox, permanent monitors).
package airnow

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"
	"time"
)

const BBox = "-125,32,-114,49" // CA+OR+WA

type Row struct {
	Lat         float64 `json:"Latitude"`
	Lon         float64 `json:"Longitude"`
	UTC         string  `json:"UTC"`
	Value       float64 `json:"Value"`
	FullAQSCode string  `json:"FullAQSCode"`
	SiteName    string  `json:"SiteName"`
}

// Time is the start of the observed hour (UTC); ok=false for the -999 missing marker.
func (r Row) Time() (time.Time, error) { return time.Parse("2006-01-02T15:04", r.UTC) }
func (r Row) Valid() bool              { return r.Value >= 0 }

type Client struct {
	BaseURL string // default https://www.airnowapi.org
	Key     string
	HTTP    *http.Client
}

func (c *Client) get(ctx context.Context, u string) ([]byte, error) {
	var last error
	for attempt := 0; attempt < 3; attempt++ {
		req, _ := http.NewRequestWithContext(ctx, "GET", u, nil)
		h := c.HTTP
		if h == nil {
			h = &http.Client{Timeout: 3 * time.Minute}
		}
		resp, err := h.Do(req)
		if err == nil {
			b, rerr := io.ReadAll(resp.Body)
			resp.Body.Close()
			if resp.StatusCode == 200 && rerr == nil {
				return b, nil
			}
			err = fmt.Errorf("airnow: HTTP %d", resp.StatusCode)
			if resp.StatusCode < 500 && resp.StatusCode != 429 {
				return nil, err
			}
		}
		last = c.redact(err)
		time.Sleep(time.Duration(attempt+1) * 2 * time.Second)
	}
	return nil, last
}

func (c *Client) redact(err error) error { // never leak the API key through url.Error text
	if c.Key == "" {
		return err
	}
	return fmt.Errorf("%s", strings.ReplaceAll(err.Error(), c.Key, "***"))
}

// Day returns every PM2.5 row in the bbox for the UTC day.
func (c *Client) Day(ctx context.Context, day time.Time) ([]Row, int, error) {
	base := c.BaseURL
	if base == "" {
		base = "https://www.airnowapi.org"
	}
	d := day.UTC().Format("2006-01-02")
	q := url.Values{"startDate": {d + "T00"}, "endDate": {d + "T23"}, "parameters": {"PM25"}, "BBOX": {BBox}, "dataType": {"C"},
		"format": {"application/json"}, "verbose": {"1"}, "monitorType": {"0"}, "API_KEY": {c.Key}}
	b, err := c.get(ctx, base+"/aq/data/?"+q.Encode())
	if err != nil {
		return nil, 0, err
	}
	var rows []Row
	if err := json.Unmarshal(b, &rows); err != nil {
		return nil, len(b), fmt.Errorf("airnow: bad JSON: %w", err)
	}
	return rows, len(b), nil
}
