package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"math/rand/v2"
	"net/http"
	"os"
	"os/signal"
	"sync"
	"sync/atomic"
	"syscall"
	"time"

	"go.opentelemetry.io/contrib/instrumentation/net/http/otelhttp"
	"go.opentelemetry.io/otel"
	"go.opentelemetry.io/otel/codes"
)

const maxInFlight = 64

type settings struct {
	RPS          int     `json:"rps"`
	ErrorPercent float64 `json:"error_percent"`
	MinDelayMS   int     `json:"min_delay_ms"`
	MaxDelayMS   int     `json:"max_delay_ms"`
	LogEvery     int     `json:"log_every"`
}

func (s settings) validate() error {
	if s.RPS < 0 || s.RPS > 500 {
		return errors.New("rps must be between 0 and 500")
	}
	if !(s.ErrorPercent >= 0 && s.ErrorPercent <= 100) {
		return errors.New("error_percent must be between 0 and 100")
	}
	if s.MinDelayMS < 0 || s.MaxDelayMS < s.MinDelayMS || s.MaxDelayMS > 2000 {
		return errors.New("require 0 <= min_delay_ms <= max_delay_ms <= 2000")
	}
	if s.LogEvery < 0 || s.LogEvery > 10000 {
		return errors.New("log_every must be between 0 and 10000")
	}
	return nil
}

func env(key, fallback string) string {
	if value := os.Getenv(key); value != "" {
		return value
	}
	return fallback
}

func main() {
	if err := run(); err != nil {
		log.Fatal(err)
	}
}

func run() error {
	role := env("ROLE", "worker")
	if role != "generator" && role != "gateway" && role != "worker" {
		return fmt.Errorf("invalid ROLE %q", role)
	}
	ctx, stop := signal.NotifyContext(context.Background(), syscall.SIGINT, syscall.SIGTERM)
	defer stop()
	t, shutdown, err := configureTelemetry(ctx, "lab-"+role)
	if err != nil {
		return err
	}
	defer func() {
		ctx, cancel := context.WithTimeout(context.Background(), 8*time.Second)
		defer cancel()
		if err := shutdown(ctx); err != nil {
			log.Print(err)
		}
	}()
	client := &http.Client{Transport: otelhttp.NewTransport(http.DefaultTransport), Timeout: 4 * time.Second}
	mux := http.NewServeMux()
	mux.Handle("GET /metrics", t.metricsHandler)
	mux.HandleFunc("GET /healthz", func(w http.ResponseWriter, r *http.Request) { fmt.Fprintln(w, "ok") })
	var generatorDone chan struct{}
	switch role {
	case "generator":
		var current atomic.Pointer[settings]
		current.Store(&settings{RPS: 5, ErrorPercent: 5, MinDelayMS: 15, MaxDelayMS: 80, LogEvery: 1})
		mux.HandleFunc("GET /config", func(w http.ResponseWriter, r *http.Request) { writeSettings(w, *current.Load()) })
		mux.HandleFunc("PUT /config", func(w http.ResponseWriter, r *http.Request) {
			next, err := readSettings(w, r)
			if err != nil {
				http.Error(w, err.Error(), 400)
				return
			}
			current.Store(&next)
			writeSettings(w, next)
		})
		generatorDone = make(chan struct{})
		go func() {
			defer close(generatorDone)
			generate(ctx, t, client, env("GATEWAY_URL", "http://gateway:8080/work"), &current)
		}()
	case "gateway", "worker":
		target := env("WORKER_URL", "http://worker:8080/work")
		mux.Handle("POST /work", otelhttp.NewHandler(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			s, err := readSettings(w, r)
			if err != nil {
				http.Error(w, err.Error(), 400)
				return
			}
			start := time.Now()
			t.inflight.Add(r.Context(), 1)
			defer t.inflight.Add(r.Context(), -1)
			status := http.StatusOK
			if role == "gateway" {
				status = send(r.Context(), client, target, s)
			} else {
				status = work(r.Context(), s)
			}
			t.observe(r.Context(), role, status, time.Since(start), s.LogEvery)
			w.WriteHeader(status)
			fmt.Fprintln(w, http.StatusText(status))
		}), "POST /work"))
	}
	srv := &http.Server{Addr: ":8080", Handler: mux, ReadHeaderTimeout: 3 * time.Second,
		ReadTimeout: 5 * time.Second, WriteTimeout: 6 * time.Second, IdleTimeout: 30 * time.Second}
	errs := make(chan error, 1)
	go func() { errs <- srv.ListenAndServe() }()
	select {
	case err := <-errs:
		stop()
		if generatorDone != nil {
			<-generatorDone
		}
		return err
	case <-ctx.Done():
		drain, cancel := context.WithTimeout(context.Background(), 6*time.Second)
		defer cancel()
		err := srv.Shutdown(drain)
		if generatorDone != nil {
			<-generatorDone
		}
		return err
	}
}

func readSettings(w http.ResponseWriter, r *http.Request) (settings, error) {
	var s settings
	d := json.NewDecoder(http.MaxBytesReader(w, r.Body, 2048))
	d.DisallowUnknownFields()
	if err := d.Decode(&s); err != nil {
		return s, fmt.Errorf("invalid workload: %w", err)
	}
	if err := d.Decode(new(any)); err != io.EOF {
		return s, errors.New("expected one JSON object")
	}
	return s, s.validate()
}

func writeSettings(w http.ResponseWriter, s settings) {
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(s)
}

func work(ctx context.Context, s settings) int {
	delay := s.MinDelayMS + rand.IntN(s.MaxDelayMS-s.MinDelayMS+1)
	timer := time.NewTimer(time.Duration(delay) * time.Millisecond)
	defer timer.Stop()
	select {
	case <-ctx.Done():
		return http.StatusGatewayTimeout
	case <-timer.C:
		if rand.Float64() < s.ErrorPercent/100 {
			return http.StatusServiceUnavailable
		}
		return http.StatusOK
	}
}

func send(ctx context.Context, client *http.Client, target string, s settings) int {
	body, _ := json.Marshal(s)
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, target, bytes.NewReader(body))
	if err != nil {
		return http.StatusBadGateway
	}
	req.Header.Set("Content-Type", "application/json")
	reply, err := client.Do(req)
	if err != nil {
		return http.StatusBadGateway
	}
	defer reply.Body.Close()
	_, _ = io.Copy(io.Discard, reply.Body)
	return reply.StatusCode
}

func generate(ctx context.Context, t *telemetry, client *http.Client, target string, current *atomic.Pointer[settings]) {
	t.skipped.Add(ctx, 0)
	var running sync.WaitGroup
	defer running.Wait()
	limit := make(chan struct{}, maxInFlight)
	timer := time.NewTimer(time.Millisecond)
	defer timer.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-timer.C:
		}
		s := *current.Load()
		if s.RPS == 0 {
			timer.Reset(100 * time.Millisecond)
			continue
		}
		timer.Reset(time.Second / time.Duration(s.RPS))
		select {
		case limit <- struct{}{}:
			running.Go(func() {
				defer func() { <-limit }()
				requestCtx, span := otel.Tracer("telemetry-load-lab").Start(ctx, "generate request")
				defer span.End()
				t.inflight.Add(requestCtx, 1)
				defer t.inflight.Add(requestCtx, -1)
				start := time.Now()
				status := send(requestCtx, client, target, s)
				if status >= 500 {
					span.SetStatus(codes.Error, http.StatusText(status))
				}
				t.observe(requestCtx, "generate", status, time.Since(start), s.LogEvery)
			})
		default:
			t.skipped.Add(ctx, 1)
		}
	}
}
