package config

import (
	"strings"
	"testing"
)

func TestRedactOmitsConnectionInput(t *testing.T) {
	for _, dsn := range []string{
		"host=localhost password='one\\' two' password=three",
		"postgres://u:synthetic@localhost/d",
		"postgres://localhost/d?password=one&password=two",
		"postgres://u:synthetic@localhost/%zz",
		"host=localhost password=one\\ two",
		"postgres://localhost/d?options=synthetic",
	} {
		if got := Redact(dsn); got != "[REDACTED DSN]" {
			t.Fatalf("unexpected redaction: %q", got)
		}
	}
	if Redact("") != "" {
		t.Fatal("empty input changed")
	}
}

func TestRedactOmitsFragmentSecretTails(t *testing.T) {
	const tail = "defSECRETTAIL"
	for _, dsn := range []string{
		"postgres://u@h/db?password=abc#" + tail,
		"postgres://h/db?sslpassword=abc#" + tail + "&sslmode=require",
		"postgres://h/db?password=abc#" + tail + "%zz",
		"postgres://u:p%zz@h/db?password=abc#" + tail,
		"https://h:badport/db?token=****#" + tail,
		"host=h user=u password=abc#" + tail,
	} {
		got := Redact(dsn)
		if strings.Contains(got, tail) || got != "[REDACTED DSN]" {
			t.Fatalf("Redact(%q) = %q, must omit fragment secret tail", dsn, got)
		}
	}
}
