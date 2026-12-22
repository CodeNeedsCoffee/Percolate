// Package config reads the server's settings from the environment.
package config

import (
	"errors"
	"fmt"
	"net/url"
	"strconv"
)

// Config is everything a host can set.
type Config struct {
	Listen          string
	Name            string
	SupabaseURL     string
	SupabaseAnonKey string
	JWTSecret       string
	DatabaseURL     string
	LibraryDir      string
	MaxStreams      int
}

// Load reads settings through getenv, so tests need no real environment.
func Load(getenv func(string) string) (Config, error) {
	c := Config{
		Listen:          or(getenv("PERCOLATE_LISTEN"), ":8440"),
		Name:            or(getenv("PERCOLATE_NAME"), "Percolate"),
		SupabaseURL:     getenv("SUPABASE_URL"),
		SupabaseAnonKey: getenv("SUPABASE_ANON_KEY"),
		JWTSecret:       getenv("SUPABASE_JWT_SECRET"),
		DatabaseURL:     getenv("DATABASE_URL"),
		LibraryDir:      or(getenv("PERCOLATE_LIBRARY"), "/library"),
		MaxStreams:      15,
	}
	var errs []error
	if v := getenv("PERCOLATE_MAX_STREAMS"); v != "" {
		n, err := strconv.Atoi(v)
		if err != nil || n < 1 {
			errs = append(errs, fmt.Errorf("PERCOLATE_MAX_STREAMS must be a number of 1 or more, not %q", v))
		}
		c.MaxStreams = n
	}
	if u, err := url.Parse(c.SupabaseURL); err != nil || u.Host == "" || (u.Scheme != "https" && u.Scheme != "http") {
		errs = append(errs, errors.New("SUPABASE_URL must be the address of your Supabase project"))
	}
	if c.SupabaseAnonKey == "" {
		errs = append(errs, errors.New("SUPABASE_ANON_KEY is not set"))
	}
	if c.DatabaseURL == "" {
		errs = append(errs, errors.New("DATABASE_URL is not set"))
	}
	return c, errors.Join(errs...)
}

func or(v, fallback string) string {
	if v == "" {
		return fallback
	}
	return v
}
