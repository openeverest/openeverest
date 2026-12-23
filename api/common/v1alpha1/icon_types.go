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

package v1alpha1

import (
	"bytes"
	"encoding/base64"
	"errors"
	"fmt"
)

// IconData is an icon inlined as a data URL: "data:image/png;base64,…" or
// "data:image/webp;base64,…" with at most IconDataMaxBytes of image data.
// SVG is not accepted, as an SVG can carry script. It is the format of the
// hub catalog's iconData, so a catalog entry and the object it installs
// carry the same string.
//
// The CRD checks the data URL with pattern (padded standard base64), the
// image type with a rule on the first bytes of the image (the PNG
// signature, or the RIFF and WEBP tags of a WebP file), and the size with
// maxLength and a rule.
//
// maxLength is IconDataMaxLength = 23 + 21848 = 21871:
//
//   - 16 KiB of image data is 16384 bytes. Base64 writes every started group
//     of 3 bytes as 4 characters: ceil(16384 / 3) = 5462 groups, so
//     5462 * 4 = 21848 characters.
//   - The longer prefix, "data:image/webp;base64,", is 23 characters
//     ("data:image/png;base64," is 22).
//
// maxLength alone lets through up to 2 bytes more: 16385 and 16386 bytes
// also fill 5462 groups (16384 = 3 * 5461 + 1 is written with "==" padding,
// 16385 with "=", 16386 with none). The size rule therefore counts the image
// bytes exactly, as (payload length / 4) * 3 less the padding, and rejects
// more than 16384. maxLength stays as the bound CEL's cost estimate needs.
//
// Kubebuilder markers cannot reference constants: keep the markers below in
// step with IconDataMaxBytes, IconDataMaxLength, IconDataPNGPrefix and
// IconDataWebPPrefix.
//
// +kubebuilder:validation:MaxLength=21871
// +kubebuilder:validation:Pattern=`^data:image/(png|webp);base64,([A-Za-z0-9+/]{4})+([A-Za-z0-9+/]{2}==|[A-Za-z0-9+/]{3}=)?$`
// +kubebuilder:validation:XValidation:rule="self.startsWith('data:image/png;base64,iVBORw0KGgo') || (self.startsWith('data:image/webp;base64,UklGR') && size(self) >= 39 && self.substring(35, 39) == 'RUJQ')",message="must be a PNG or WebP image whose data URL media type matches its contents"
// +kubebuilder:validation:XValidation:rule="(size(self) - (self.startsWith('data:image/png;') ? 22 : 23)) / 4 * 3 - (self.endsWith('==') ? 2 : (self.endsWith('=') ? 1 : 0)) <= 16384",message="must hold at most 16 KiB (16384 bytes) of image data"
type IconData string

const (
	// IconDataMaxBytes is the most image data an IconData holds: 16 KiB.
	IconDataMaxBytes = 16 * 1024
	// IconDataPNGPrefix starts the IconData of a PNG image.
	IconDataPNGPrefix = "data:image/png;base64,"
	// IconDataWebPPrefix starts the IconData of a WebP image.
	IconDataWebPPrefix = "data:image/webp;base64,"
	// IconDataMaxLength is the maxLength of IconData: the longer prefix
	// and IconDataMaxBytes in padded base64.
	IconDataMaxLength = len(IconDataWebPPrefix) + 4*((IconDataMaxBytes+2)/3)
)

// pngSignature starts every PNG file.
const pngSignature = "\x89PNG\r\n\x1a\n"

var (
	// ErrIconTooLarge is returned for an image of more than IconDataMaxBytes.
	ErrIconTooLarge = fmt.Errorf("icon is larger than %d bytes", IconDataMaxBytes)
	// ErrIconFormat is returned for an image that is neither PNG nor WebP.
	ErrIconFormat = errors.New("icon is not a PNG or WebP image")
)

// IconDataFromImage returns the IconData of a PNG or WebP image, read from
// its first bytes. It does not decode or resize the image.
func IconDataFromImage(image []byte) (IconData, error) {
	var prefix string
	switch {
	case bytes.HasPrefix(image, []byte(pngSignature)):
		prefix = IconDataPNGPrefix
	case len(image) >= 12 && string(image[0:4]) == "RIFF" && string(image[8:12]) == "WEBP":
		prefix = IconDataWebPPrefix
	default:
		return "", ErrIconFormat
	}
	if len(image) > IconDataMaxBytes {
		return "", ErrIconTooLarge
	}
	return IconData(prefix + base64.StdEncoding.EncodeToString(image)), nil
}
