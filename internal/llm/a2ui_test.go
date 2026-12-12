package llm

import (
	"errors"
	"strings"
	"testing"
)

var known = Known{Sites: map[int64]bool{1: true, 2: true, 23: true}, Alerts: map[int64]bool{7: true}}

func TestValidateAccepts(t *testing.T) {
	for name, in := range map[string]string{
		"all four":   `{"components":[{"type":"ranked-site-list","lead_h":12},{"type":"map-focus","site_id":23,"lead_h":6},{"type":"fan-chart","site_id":23},{"type":"alert-summary","alert_id":7}]}`,
		"subset":     `{"components":[{"type":"ranked-site-list","lead_h":3,"site_ids":[1,2]}]}`,
		"fenced":     "```json\n{\"components\":[{\"type\":\"fan-chart\",\"site_id\":1}]}\n```",
		"whitespace": "\n  {\"components\": [ {\"type\": \"map-focus\", \"site_id\": 2} ]}  \n",
	} {
		l, err := Validate(in, known)
		if err != nil || len(l.Components) == 0 {
			t.Errorf("%s: want ok, got %v", name, err)
		}
	}
}

func TestValidateRejectsEverythingElse(t *testing.T) {
	big := `{"components":[` + strings.Repeat(`{"type":"fan-chart","site_id":1},`, 9) + `{"type":"fan-chart","site_id":2}]}`
	cases := map[string]string{
		"empty":                `{"components":[]}`,
		"not json":             `Sure! Here is your briefing: PM2.5 will reach 80`,
		"prose around":         `Here you go: {"components":[{"type":"fan-chart","site_id":1}]} hope that helps`,
		"extra top-level key":  `{"headline":"Smoke at 80 ug/m3","components":[{"type":"fan-chart","site_id":1}]}`,
		"free text field":      `{"components":[{"type":"fan-chart","site_id":1,"caption":"PM2.5 is 80"}]}`,
		"numeric value field":  `{"components":[{"type":"fan-chart","site_id":1,"pm25":80}]}`,
		"unknown type":         `{"components":[{"type":"heatmap","site_id":1}]}`,
		"site id as string":    `{"components":[{"type":"fan-chart","site_id":"1"}]}`,
		"site id float":        `{"components":[{"type":"fan-chart","site_id":1.5}]}`,
		"site id exponent":     `{"components":[{"type":"fan-chart","site_id":1e0}]}`,
		"unknown site":         `{"components":[{"type":"fan-chart","site_id":999}]}`,
		"unknown alert":        `{"components":[{"type":"alert-summary","alert_id":8}]}`,
		"lead not modelled":    `{"components":[{"type":"ranked-site-list","lead_h":4}]}`,
		"lead interpolated":    `{"components":[{"type":"ranked-site-list","lead_h":6.5}]}`,
		"missing required":     `{"components":[{"type":"map-focus"}]}`,
		"site_ids unknown":     `{"components":[{"type":"ranked-site-list","lead_h":6,"site_ids":[1,404]}]}`,
		"site_ids not a list":  `{"components":[{"type":"ranked-site-list","lead_h":6,"site_ids":1}]}`,
		"duplicate":            `{"components":[{"type":"fan-chart","site_id":1},{"type":"fan-chart","site_id":1}]}`,
		"too many":             big,
		"two objects":          `{"components":[{"type":"fan-chart","site_id":1}]}{"components":[]}`,
		"oversize":             `{"components":[{"type":"fan-chart","site_id":1}]}` + strings.Repeat(" ", MaxOutputByte),
		"field wrong for type": `{"components":[{"type":"fan-chart","site_id":1,"lead_h":6}]}`,
	}
	for name, in := range cases {
		if _, err := Validate(in, known); !errors.Is(err, ErrInvalid) {
			t.Errorf("%s: want ErrInvalid, got %v", name, err)
		}
	}
}

func TestValidatedLayoutCannotCarryText(t *testing.T) {
	l, err := Validate(`{"components":[{"type":"map-focus","site_id":23,"lead_h":12}]}`, known)
	if err != nil {
		t.Fatal(err)
	}
	c := l.Components[0]
	if c.Type != "map-focus" || *c.SiteID != 23 || *c.LeadH != 12 || c.AlertID != nil || c.SiteIDs != nil {
		t.Fatalf("%+v", c)
	}
}
