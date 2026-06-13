// Copyright The OpenTelemetry Authors
// SPDX-License-Identifier: Apache-2.0

package k8sapi

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"go.opentelemetry.io/collector/pdata/pcommon"
	conventions "go.opentelemetry.io/otel/semconv/v1.40.0"

	"github.com/open-telemetry/opentelemetry-collector-contrib/processor/resourcedetectionprocessor/internal"
)

func TestEntityRefs(t *testing.T) {
	d := &detector{}

	t.Run("node uid present: global identity", func(t *testing.T) {
		res := pcommon.NewResource()
		res.Attributes().PutStr(string(conventions.K8SNodeUIDKey), "uid-1")
		res.Attributes().PutStr(string(conventions.K8SNodeNameKey), "node-1")

		refs := d.EntityRefs(res)
		require.Len(t, refs, 1)
		assert.Equal(t, internal.EntityTypeK8sNode, refs[0].Type)
		assert.Equal(t, []string{string(conventions.K8SNodeUIDKey)}, refs[0].IDKeys)
		assert.Equal(t, []string{string(conventions.K8SNodeNameKey)}, refs[0].DescriptionKeys)
		assert.Empty(t, refs[0].IDContextTypeCandidates)
	})

	t.Run("node name only: cluster-scoped identity", func(t *testing.T) {
		res := pcommon.NewResource()
		res.Attributes().PutStr(string(conventions.K8SNodeNameKey), "node-1")

		refs := d.EntityRefs(res)
		require.Len(t, refs, 1)
		assert.Equal(t, []string{string(conventions.K8SNodeNameKey)}, refs[0].IDKeys)
		assert.Equal(t, []string{internal.EntityTypeK8sCluster}, refs[0].IDContextTypeCandidates)
	})

	t.Run("cluster uid present: cluster entity added", func(t *testing.T) {
		res := pcommon.NewResource()
		res.Attributes().PutStr(string(conventions.K8SNodeNameKey), "node-1")
		res.Attributes().PutStr(string(conventions.K8SClusterUIDKey), "cluster-uid-1")

		refs := d.EntityRefs(res)
		require.Len(t, refs, 2)
		assert.Equal(t, internal.EntityTypeK8sCluster, refs[1].Type)
		assert.Equal(t, []string{string(conventions.K8SClusterUIDKey)}, refs[1].IDKeys)
		assert.Empty(t, refs[1].IDContextTypeCandidates)
	})
}
