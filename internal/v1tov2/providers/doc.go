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

// Package providers chooses, for each engine an OpenEverest v1 installation
// uses, the provider release that takes its clusters over in v2
// (openeverest/openeverest#3911).
//
// The migration tool installs the core it is built with, but provider
// releases follow their own schedule, so the tool chooses them when it runs.
// For each engine in use, Select picks the newest release in the Plugin Hub
// index that:
//
//  1. runs on the target core: its contractVersion is inside the contract
//     window of the core this tool is built from (RuleContract);
//  2. bundles the operator minor every DB namespace runs in v1, at the same
//     patch or later, or a later minor no further ahead than the engine's
//     operator minor skew, 0 by default (RuleOperator);
//  3. keeps every cluster's crVersion inside that operator's window of three
//     minors (RuleCRVersion);
//  4. has a bundle for every engine build in use (RuleBuilds);
//  5. is at or above the adoption-ready floor the tool carries for the
//     engine (RuleFloor);
//  6. has no adoption status in the index other than ok
//     (RuleAdoptionStatus, openeverest/hub#193): the floor protects the
//     releases this tool knows of, the index the ones that break adoption
//     after it is released. broken is final; a status this tool doesn't
//     know only keeps the tool from choosing the release by itself.
//
// The index provides rules 1, 5 and 6. Rules 2 to 4 need the provider chart: the
// operator version is the appVersion of the operator chart it bundles, and the
// bundles come from the version catalog it ships (generated/provider-spec.yaml).
// OCICharts pulls charts from their registry and keeps them for the run, and
// in a directory if asked; DirCharts reads such a directory, for
// installations that cannot reach the registry.
// The same applies to the monitoring-pmm integration when a cluster is
// monitored, with rules 1, 5 and 6 only.
//
// A pin (--provider <engine>=<version>) replaces "newest" and bypasses the
// floor and an adoption status this tool doesn't know, with a warning: a
// release the index marks broken for adoption can't be pinned. When nothing qualifies, the result says why for
// every release considered and what to do.
package providers
