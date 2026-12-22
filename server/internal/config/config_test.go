package config

import "testing"

func env(m map[string]string) func(string) string { return func(k string) string { return m[k] } }

func TestLoad(t *testing.T) {
	good := map[string]string{"SUPABASE_URL": "https://x.supabase.co", "SUPABASE_ANON_KEY": "k", "DATABASE_URL": "postgres://x"}
	c, err := Load(env(good))
	if err != nil || c.Listen != ":8440" || c.MaxStreams != 15 {
		t.Fatalf("defaults: %+v %v", c, err)
	}
	if _, err := Load(env(nil)); err == nil {
		t.Fatal("missing settings were accepted")
	}
	good["PERCOLATE_MAX_STREAMS"] = "0"
	if _, err := Load(env(good)); err == nil {
		t.Fatal("zero streams was accepted")
	}
}
