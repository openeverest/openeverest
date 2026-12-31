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
	"errors"
	"fmt"
	"os"
	"path"
	"strconv"
	"strings"
)

// FaultEnv is the environment variable that injects faults, for the
// end-to-end tests. It holds one or more specs separated by commas, each
// <mode>:<pattern>[:<n>]. pattern is matched with path.Match against the
// full ID of a step, e.g. switch/remove-olm or adopt/*/*/handover.
const FaultEnv = "OPENEVEREST_V1TOV2_FAULT"

// ExitCrash is the exit status of an injected crash, that of a process
// killed by SIGKILL.
const ExitCrash = 137

// FaultMode is what an injected fault does.
type FaultMode string

const (
	// FailBefore has the step fail before it runs, with ErrInjected.
	FailBefore FaultMode = "fail-before"
	// CrashAfter exits with ExitCrash right after the step is recorded
	// done.
	CrashAfter FaultMode = "crash-after"
	// CrashMid exits with ExitCrash right after the step's n-th mutating
	// request to the API server gets its response, before the step is
	// recorded done.
	CrashMid FaultMode = "crash-mid"
)

// ErrInjected is the error of a step a fail-before fault fails.
var ErrInjected = errors.New("injected fault")

// Fault is one fault to inject.
type Fault struct {
	Mode    FaultMode
	Pattern string
	// N is the request crash-mid crashes after, 1 by default.
	N int
}

func (f Fault) String() string {
	if f.Mode == CrashMid {
		return fmt.Sprintf("%s:%s:%d", f.Mode, f.Pattern, f.N)
	}
	return fmt.Sprintf("%s:%s", f.Mode, f.Pattern)
}

func (f Fault) matches(mode FaultMode, stepID string) bool {
	if f.Mode != mode || stepID == "" {
		return false
	}
	ok, _ := path.Match(f.Pattern, stepID)
	return ok
}

// Faults are the faults to inject.
type Faults []Fault

// ParseFaults parses the value of FaultEnv.
func ParseFaults(s string) (Faults, error) {
	var faults Faults
	for spec := range strings.SplitSeq(s, ",") {
		spec = strings.TrimSpace(spec)
		if spec == "" {
			continue
		}
		parts := strings.Split(spec, ":")
		if len(parts) < 2 || len(parts) > 3 || parts[1] == "" {
			return nil, fmt.Errorf("invalid fault %q: want <mode>:<pattern>[:<n>]", spec)
		}
		f := Fault{Mode: FaultMode(parts[0]), Pattern: parts[1], N: 1}
		switch f.Mode {
		case FailBefore, CrashAfter:
			if len(parts) == 3 {
				return nil, fmt.Errorf("invalid fault %q: only %s takes a count", spec, CrashMid)
			}
		case CrashMid:
			if len(parts) == 3 {
				n, err := strconv.Atoi(parts[2])
				if err != nil || n < 1 {
					return nil, fmt.Errorf("invalid fault %q: the count must be a positive integer", spec)
				}
				f.N = n
			}
		default:
			return nil, fmt.Errorf("invalid fault %q: the mode must be %s, %s or %s", spec, FailBefore, CrashAfter, CrashMid)
		}
		if _, err := path.Match(f.Pattern, ""); err != nil {
			return nil, fmt.Errorf("invalid fault %q: %w", spec, err)
		}
		faults = append(faults, f)
	}
	return faults, nil
}

// FaultsFromEnv returns the faults FaultEnv sets.
func FaultsFromEnv() (Faults, error) {
	return ParseFaults(os.Getenv(FaultEnv))
}

func (fs Faults) String() string {
	s := make([]string, len(fs))
	for i, f := range fs {
		s[i] = f.String()
	}
	return strings.Join(s, ",")
}

// FailBefore reports whether the step stepID must fail before it runs.
func (fs Faults) FailBefore(stepID string) bool {
	for _, f := range fs {
		if f.matches(FailBefore, stepID) {
			return true
		}
	}
	return false
}

// CrashAfter reports whether to crash once stepID is recorded done.
func (fs Faults) CrashAfter(stepID string) bool {
	for _, f := range fs {
		if f.matches(CrashAfter, stepID) {
			return true
		}
	}
	return false
}

// CrashMid returns the mutating request of stepID after which to crash,
// 0 for none.
func (fs Faults) CrashMid(stepID string) int {
	for _, f := range fs {
		if f.matches(CrashMid, stepID) {
			return f.N
		}
	}
	return 0
}
