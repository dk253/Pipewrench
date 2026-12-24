// Package log replaces the upstream plugin's seelog-based logger with a tiny
// adapter that forwards to a printf-style function. Trace and Debug messages
// are dropped unless Debug is set. Every message passes through Redact so
// secrets (session token, stream URL) never reach the sink.
//
// PipeWrench modification (see ../../UPSTREAM.md).
package log

import (
	"errors"
	"fmt"
	"strings"
	"sync"
)

// BasicT is the upstream logger interface, unchanged.
type BasicT interface {
	Tracef(format string, params ...interface{})
	Debugf(format string, params ...interface{})
	Infof(format string, params ...interface{})
	Warnf(format string, params ...interface{}) error
	Errorf(format string, params ...interface{}) error
	Criticalf(format string, params ...interface{}) error
	Trace(v ...interface{})
	Debug(v ...interface{})
	Info(v ...interface{})
	Warn(v ...interface{}) error
	Error(v ...interface{}) error
	Critical(v ...interface{}) error
	Flush()
	Close()
}

// T is the upstream logger interface, unchanged.
type T interface {
	BasicT
	WithContext(context ...string) (contextLogger T)
}

// Func is a T that forwards to Sink.
type Func struct {
	Sink  func(format string, args ...any)
	Verbose bool

	mu      sync.RWMutex
	secrets []string
}

// New returns a logger forwarding to sink (nil discards).
func New(sink func(format string, args ...any), debug bool) *Func {
	return &Func{Sink: sink, Verbose: debug}
}

// AddSecret registers a string that must never be logged.
func (l *Func) AddSecret(s string) {
	if len(s) < 4 {
		return
	}
	l.mu.Lock()
	l.secrets = append(l.secrets, s)
	l.mu.Unlock()
}

// Redact replaces every registered secret in s.
func (l *Func) Redact(s string) string {
	l.mu.RLock()
	defer l.mu.RUnlock()
	for _, sec := range l.secrets {
		s = strings.ReplaceAll(s, sec, "[redacted]")
	}
	return s
}

func (l *Func) emit(level, msg string) string {
	msg = l.Redact(msg)
	if l.Sink != nil {
		l.Sink("%s", level+msg)
	}
	return msg
}

func (l *Func) Tracef(string, ...interface{}) {}
func (l *Func) Trace(...interface{})          {}

func (l *Func) Debugf(format string, params ...interface{}) {
	if l.Verbose {
		l.emit("debug: ", fmt.Sprintf(format, params...))
	}
}

func (l *Func) Debug(v ...interface{}) {
	if l.Verbose {
		l.emit("debug: ", fmt.Sprint(v...))
	}
}

func (l *Func) Infof(format string, params ...interface{}) {
	l.emit("", fmt.Sprintf(format, params...))
}
func (l *Func) Info(v ...interface{}) { l.emit("", fmt.Sprint(v...)) }

func (l *Func) Warnf(format string, params ...interface{}) error {
	return errors.New(l.emit("warning: ", fmt.Sprintf(format, params...)))
}

func (l *Func) Warn(v ...interface{}) error {
	return errors.New(l.emit("warning: ", fmt.Sprint(v...)))
}

func (l *Func) Errorf(format string, params ...interface{}) error {
	return errors.New(l.emit("error: ", fmt.Sprintf(format, params...)))
}

func (l *Func) Error(v ...interface{}) error {
	return errors.New(l.emit("error: ", fmt.Sprint(v...)))
}

func (l *Func) Criticalf(format string, params ...interface{}) error {
	return errors.New(l.emit("critical: ", fmt.Sprintf(format, params...)))
}

func (l *Func) Critical(v ...interface{}) error {
	return errors.New(l.emit("critical: ", fmt.Sprint(v...)))
}

func (l *Func) Flush() {}
func (l *Func) Close() {}

// WithContext returns l (context prefixes aren't used).
func (l *Func) WithContext(...string) T { return l }

// Discard is a logger that drops everything.
var Discard T = New(nil, false)
