package main

import (
	"flag"
	"testing"
)

func TestListenAddr(t *testing.T) {
	for _, c := range []struct {
		flagVal  string
		explicit bool
		port     string
		want     string
	}{
		{"127.0.0.1:8090", false, "", "127.0.0.1:8090"},     // local dev: unchanged
		{"127.0.0.1:8090", false, "10000", "0.0.0.0:10000"}, // platform-assigned port (Render): all interfaces
		{"127.0.0.1:9999", true, "10000", "127.0.0.1:9999"}, // an explicit --addr always wins
	} {
		if got := listenAddr(c.flagVal, c.explicit, c.port); got != c.want {
			t.Errorf("%+v -> %q want %q", c, got, c.want)
		}
	}
}

func TestFlagSetDetectsExplicitAddr(t *testing.T) {
	fs := flag.NewFlagSet("x", flag.ContinueOnError)
	fs.String("addr", "d", "")
	_ = fs.Parse(nil)
	if flagSet(fs, "addr") {
		t.Fatal("default is not explicit")
	}
	fs = flag.NewFlagSet("x", flag.ContinueOnError)
	fs.String("addr", "d", "")
	_ = fs.Parse([]string{"--addr", "1.2.3.4:1"})
	if !flagSet(fs, "addr") {
		t.Fatal("explicit --addr not detected")
	}
}
