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
	"strconv"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/mock"
	"github.com/stretchr/testify/require"

	api "github.com/openeverest/openeverest/v2/internal/server/api"
	"github.com/openeverest/openeverest/v2/internal/server/handlers"
)

// reviewItems returns n items with distinct IDs, the first expanded of
// which set expand.
func reviewItems(n, expanded int) []api.SelfAccessReviewItem {
	items := make([]api.SelfAccessReviewItem, 0, n)
	for i := range n {
		item := api.SelfAccessReviewItem{Id: strconv.Itoa(i), Operation: "listInstances"}
		if i < expanded {
			item.Expand = new("namespace")
		}
		items = append(items, item)
	}
	return items
}

func TestValidate_CreateSelfAccessReview(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name    string
		items   []api.SelfAccessReviewItem
		wantErr string
	}{
		{
			name: "no items",
		},
		{
			name:  "at the caps",
			items: reviewItems(maxReviewItems, maxExpandedReviewItems),
		},
		{
			name:    "too many items",
			items:   reviewItems(maxReviewItems+1, 0),
			wantErr: "257 items, at most 256 are allowed",
		},
		{
			name:    "too many items set expand",
			items:   reviewItems(10, maxExpandedReviewItems+1),
			wantErr: "5 items set expand, at most 4 may",
		},
		{
			name: "an ID used twice",
			items: []api.SelfAccessReviewItem{
				{Id: "a", Operation: "listInstances"},
				{Id: "b", Operation: "listInstances"},
				{Id: "a", Operation: "deleteInstance"},
			},
			wantErr: `items[2]: id "a" is used by an earlier item`,
		},
		{
			// An item is answered in place, so an unknown operation is
			// not a malformed request.
			name:  "an unknown operation",
			items: []api.SelfAccessReviewItem{{Id: "a", Operation: "noSuchOperation"}},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			review := &api.SelfAccessReviewRequest{Items: tt.items}
			next := &handlers.MockHandler{}
			next.On("CreateSelfAccessReview", mock.Anything, review).Return(&api.SelfAccessReview{}, nil)
			h := &validateHandler{next: next}

			got, err := h.CreateSelfAccessReview(t.Context(), review)
			if tt.wantErr != "" {
				require.ErrorIs(t, err, ErrInvalidRequest)
				require.ErrorContains(t, err, tt.wantErr)
				next.AssertNotCalled(t, "CreateSelfAccessReview", mock.Anything, mock.Anything)
				return
			}
			require.NoError(t, err)
			assert.Equal(t, &api.SelfAccessReview{}, got)
		})
	}
}
