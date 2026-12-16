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

package validation

import (
	"context"
	"fmt"

	api "github.com/openeverest/openeverest/v2/internal/server/api"
)

const (
	// maxReviewItems is the most items a review request may ask about.
	// The OpenAPI schema says so too, as maxItems.
	maxReviewItems = 256
	// maxExpandedReviewItems is the most items of a review request that
	// may set expand.
	maxExpandedReviewItems = 4
)

// CreateSelfAccessReview rejects a malformed review request: one over a
// cap, or one that uses an item ID twice, so its answers could not be told
// apart. Anything wrong with a single item is answered in place, so one bad
// item never fails the others.
func (h *validateHandler) CreateSelfAccessReview(ctx context.Context, review *api.SelfAccessReviewRequest) (*api.SelfAccessReview, error) {
	if len(review.Items) > maxReviewItems {
		return nil, fmt.Errorf("%w: %d items, at most %d are allowed", ErrInvalidRequest, len(review.Items), maxReviewItems)
	}
	ids := make(map[string]struct{}, len(review.Items))
	expanded := 0
	for i, item := range review.Items {
		if _, ok := ids[item.Id]; ok {
			return nil, fmt.Errorf("%w: items[%d]: id %q is used by an earlier item", ErrInvalidRequest, i, item.Id)
		}
		ids[item.Id] = struct{}{}
		if item.Expand != nil {
			expanded++
		}
	}
	if expanded > maxExpandedReviewItems {
		return nil, fmt.Errorf("%w: %d items set expand, at most %d may", ErrInvalidRequest, expanded, maxExpandedReviewItems)
	}
	return h.next.CreateSelfAccessReview(ctx, review)
}

func (h *validateHandler) GetWhoAmI(ctx context.Context) (*api.WhoAmI, error) {
	return h.next.GetWhoAmI(ctx)
}

func (h *validateHandler) GetAuthorizationRevision(ctx context.Context) (*api.AuthorizationRevision, error) {
	return h.next.GetAuthorizationRevision(ctx)
}
