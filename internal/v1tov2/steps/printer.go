// Copyright (C) 2026 The OpenEverest Contributors
//
// Licensed under the Apache License, Version 2.0 (the "License");
// you may not use this file except in compliance with the License.
// You may obtain a copy of the License at
//
// http://www.apache.org/licenses/LICENSE-2.0
//
// Unless required by applicable law or agreed to in writing, software
// distributed under the License is distributed on an "AS IS" BASIS,
// WITHOUT WARRANTIES OR CONDITIONS OF ANY KIND, either express or implied.
// See the License for the specific language governing permissions and
// limitations under the License.

package steps

import (
	"fmt"
	"io"
	"strings"
	"sync"
	"time"
)

// statusEvery is how often a wait prints its status when the output isn't
// a terminal, where it can't refresh the line in place.
const statusEvery = 30 * time.Second

// Printer writes the progress of the phases for people, and copies every
// line to the debug log. Lines are plain text: with --json they go to
// stderr, so that stdout carries only the JSON.
type Printer struct {
	w   io.Writer
	tty bool
	log *DebugLog

	mu sync.Mutex
	// refreshing is set when the last line written is a status a TTY
	// refreshes in place.
	refreshing bool
	// lastStatus is when the last status was printed, without a TTY.
	lastStatus time.Time
	// statusEvery is statusEvery but in tests.
	statusEvery time.Duration
}

// NewPrinter returns a printer to w. tty says whether w is a terminal.
func NewPrinter(w io.Writer, tty bool, log *DebugLog) *Printer {
	return &Printer{w: w, tty: tty, log: log, statusEvery: statusEvery}
}

// Log returns the debug log.
func (p *Printer) Log() *DebugLog { return p.log }

// TTY reports whether the output is a terminal.
func (p *Printer) TTY() bool { return p.tty }

// Printf writes a line.
func (p *Printer) Printf(format string, args ...any) {
	p.line(fmt.Sprintf(format, args...))
}

// Step writes the title of step k of n of scope: "[switch 6/13] Remove the
// v1 OLM operators".
func (p *Printer) Step(scope string, k, n int, title string) {
	p.Printf("[%s %d/%d] %s", scope, k, n, title)
}

// Actionf writes an action of the current step, indented below its title,
// e.g. "delete Subscription db-a/pxc (uid 7d3…)".
func (p *Printer) Actionf(format string, args ...any) {
	p.line("  " + fmt.Sprintf(format, args...))
}

// Statusf writes the status of a wait. A terminal refreshes it in place;
// otherwise it is written when force is set, and then at most every 30s.
func (p *Printer) Statusf(force bool, format string, args ...any) {
	s := "  " + fmt.Sprintf(format, args...)
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.tty {
		fmt.Fprintf(p.w, "\r\033[K%s", s)
		p.refreshing = true
		return
	}
	now := time.Now()
	if !force && now.Sub(p.lastStatus) < p.statusEvery {
		return
	}
	p.lastStatus = now
	p.log.Printf("%s", s)
	fmt.Fprintln(p.w, s)
}

func (p *Printer) line(s string) {
	s = strings.TrimRight(s, "\n")
	p.log.Printf("%s", s)
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.refreshing {
		fmt.Fprintln(p.w)
		p.refreshing = false
	}
	fmt.Fprintln(p.w, s)
}

// FormatDuration writes d as people read it, to the second: 41s, 2m5s.
func FormatDuration(d time.Duration) string {
	if d < time.Second {
		return d.Round(time.Millisecond).String()
	}
	return d.Round(time.Second).String()
}

// clock writes d as m:ss.
func clock(d time.Duration) string {
	d = d.Round(time.Second)
	return fmt.Sprintf("%d:%02d", int(d.Minutes()), int(d.Seconds())%60)
}
