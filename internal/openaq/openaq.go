// Package openaq fetches hourly PM2.5 for a sensor from OpenAQ v3 (API key in header X-API-Key).
package openaq

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"time"
)

type Hour struct {
	TS    time.Time
	Value float64
}

type Client struct {
	BaseURL string // default https://api.openaq.org
	Key     string
	HTTP    *http.Client
}

func (c *Client) Hours(ctx context.Context, sensorID string, from, to time.Time) ([]Hour, error) {
	base := c.BaseURL
	if base == "" {
		base = "https://api.openaq.org"
	}
	var out []Hour
	for page := 1; ; page++ {
		q := url.Values{"datetime_from": {from.UTC().Format(time.RFC3339)}, "datetime_to": {to.UTC().Format(time.RFC3339)}, "limit": {"1000"}, "page": {fmt.Sprint(page)}}
		req, _ := http.NewRequestWithContext(ctx, "GET", fmt.Sprintf("%s/v3/sensors/%s/hours?%s", base, url.PathEscape(sensorID), q.Encode()), nil)
		req.Header.Set("X-API-Key", c.Key)
		h := c.HTTP
		if h == nil {
			h = &http.Client{Timeout: 2 * time.Minute}
		}
		resp, err := h.Do(req)
		if err != nil {
			return nil, fmt.Errorf("openaq: request failed")
		}
		b, _ := io.ReadAll(resp.Body)
		resp.Body.Close()
		if resp.StatusCode == 429 {
			time.Sleep(10 * time.Second)
			page--
			continue
		}
		if resp.StatusCode != 200 {
			return nil, fmt.Errorf("openaq: HTTP %d", resp.StatusCode)
		}
		var j struct {
			Results []struct {
				Value  *float64 `json:"value"`
				Period struct {
					From struct {
						UTC string `json:"utc"`
					} `json:"datetimeFrom"`
				} `json:"period"`
			} `json:"results"`
		}
		if err := json.Unmarshal(b, &j); err != nil {
			return nil, fmt.Errorf("openaq: bad JSON: %w", err)
		}
		for _, r := range j.Results {
			t, err := time.Parse(time.RFC3339, r.Period.From.UTC)
			if err != nil || r.Value == nil || *r.Value < 0 {
				continue
			}
			out = append(out, Hour{t.UTC(), *r.Value})
		}
		if len(j.Results) < 1000 {
			return out, nil
		}
	}
}
