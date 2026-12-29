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

package report

import "errors"

// The errors below are those of the error contract: the exit status of the
// tool tells them apart (see cli.ExitStatus).
var (
	// ErrPrecondition is the error of a phase that refused to start, before
	// it changed anything: the work directory is of another cluster, the
	// phases run out of order, the lockfile changed, or another build of the
	// tool started the migration.
	ErrPrecondition = errors.New("precondition not met")
	// ErrVerification is the error of a phase that made a change, and then
	// found that a database is not as it must be, e.g. a pod restarted
	// during switch or a credential changed during adopt. A person must
	// look before anything runs again.
	ErrVerification = errors.New("verification failed")
)

// Failure says what failed in a phase, in the terms of the error contract:
// what failed, what it means for the databases, whether running the phase
// again is safe, and what to run next.
type Failure struct {
	// Phase and Step are the phase, or the scope, e.g. adopt/db-a/orders,
	// and the ID of the step that failed.
	Phase string `json:"phase"`
	Step  string `json:"step,omitempty"`
	// What is what failed, e.g. "delete Subscription db-a/pxc-operator:
	// connection refused".
	What string `json:"what"`
	// Databases is the situation of the databases now.
	Databases string `json:"databases,omitempty"`
	// RerunSafe is whether running the phase again is safe.
	RerunSafe bool `json:"rerunSafe"`
	// Next is the command to run next, or what to do.
	Next string `json:"next,omitempty"`
}

// Failer is an error that carries a Failure. Finish records it in the
// report.
type Failer interface {
	error
	ReportFailure() *Failure
}

// FailureOf returns the Failure err carries, or nil.
func FailureOf(err error) *Failure {
	if f, ok := errors.AsType[Failer](err); ok {
		return f.ReportFailure()
	}
	return nil
}
