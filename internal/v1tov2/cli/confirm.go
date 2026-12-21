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

package cli

import (
	"bufio"
	"fmt"
	"strings"
)

// Confirm asks to confirm what the phase is about to do, what, by typing
// the name of the kubeconfig context. --yes confirms without asking.
// Without a terminal to ask on, or when the answer isn't the name, it
// returns an error that wraps ErrNotConfirmed: the phase must stop before
// changing anything.
func (e *Env) Confirm(what string) error {
	if e.Options.Yes {
		return nil
	}
	name := e.confirmName()
	if !e.terminal {
		return fmt.Errorf("%w: %s. There is no terminal to confirm it on: pass --yes to confirm it", ErrNotConfirmed, what)
	}
	e.Printer.Printf("%s.", what)
	fmt.Fprintf(e.stderr, "Type %q to continue: ", name)
	if e.answers == nil {
		// One reader for every question, as it may read ahead.
		e.answers = bufio.NewReader(e.in)
	}
	line, err := e.answers.ReadString('\n')
	if err != nil && line == "" {
		return fmt.Errorf("%w: no answer", ErrNotConfirmed)
	}
	if got := strings.TrimSpace(line); got != name {
		return fmt.Errorf("%w: typed %q, not %q", ErrNotConfirmed, got, name)
	}
	return nil
}

// confirmName is the name to type: the kubeconfig context, or the system
// namespace when the tool runs in a Pod, without one.
func (e *Env) confirmName() string {
	if e.Cluster.Context != "" {
		return e.Cluster.Context
	}
	return e.Cluster.Namespace
}
