// Copyright The OpenTelemetry Authors
// SPDX-License-Identifier: Apache-2.0

package system

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"go.opentelemetry.io/collector/pdata/pcommon"
	conventions "go.opentelemetry.io/otel/semconv/v1.40.0"

	"github.com/open-telemetry/opentelemetry-collector-contrib/processor/resourcedetectionprocessor/internal"
)

func TestEntityRefs(t *testing.T) {
	d := &Detector{}

	t.Run("host.id present", func(t *testing.T) {
		res := pcommon.NewResource()
		res.Attributes().PutStr(string(conventions.HostIDKey), "h-1")
		res.Attributes().PutStr(string(conventions.HostNameKey), "host-1")
		res.Attributes().PutStr(string(conventions.OSTypeKey), "linux")

		refs := d.EntityRefs(res)
		require.Len(t, refs, 1)
		assert.Equal(t, internal.EntityTypeHost, refs[0].Type)
		assert.Equal(t, []string{string(conventions.HostIDKey)}, refs[0].IDKeys)
		assert.Equal(t, []string{string(conventions.HostNameKey), string(conventions.OSTypeKey)}, refs[0].DescriptionKeys)
		assert.Empty(t, refs[0].IDContextTypeCandidates, "host.id is globally unique")
	})

	t.Run("fallback to host.name", func(t *testing.T) {
		res := pcommon.NewResource()
		res.Attributes().PutStr(string(conventions.HostNameKey), "host-1")

		refs := d.EntityRefs(res)
		require.Len(t, refs, 1)
		assert.Equal(t, []string{string(conventions.HostNameKey)}, refs[0].IDKeys)
		assert.Empty(t, refs[0].IDContextTypeCandidates, "context of a host name is unknown to the system detector")
	})

	t.Run("no identity detected", func(t *testing.T) {
		assert.Empty(t, d.EntityRefs(pcommon.NewResource()))
	})
}
