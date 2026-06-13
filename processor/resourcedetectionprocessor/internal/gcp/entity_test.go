// Copyright The OpenTelemetry Authors
// SPDX-License-Identifier: Apache-2.0

package gcp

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

	t.Run("gce: cloud.account only", func(t *testing.T) {
		res := pcommon.NewResource()
		res.Attributes().PutStr(string(conventions.CloudProviderKey), "gcp")
		res.Attributes().PutStr(string(conventions.CloudAccountIDKey), "proj-1")
		res.Attributes().PutStr(string(conventions.CloudPlatformKey), "gcp_compute_engine")

		refs := d.EntityRefs(res)
		require.Len(t, refs, 1)
		assert.Equal(t, internal.EntityTypeCloudAccount, refs[0].Type)
		assert.Equal(t, []string{string(conventions.CloudProviderKey), string(conventions.CloudAccountIDKey)}, refs[0].IDKeys)
		assert.Equal(t, []string{string(conventions.CloudPlatformKey)}, refs[0].DescriptionKeys)
		assert.Empty(t, refs[0].IDContextTypeCandidates)
	})

	t.Run("gke: k8s.cluster scoped to cloud.account", func(t *testing.T) {
		res := pcommon.NewResource()
		res.Attributes().PutStr(string(conventions.CloudProviderKey), "gcp")
		res.Attributes().PutStr(string(conventions.CloudAccountIDKey), "proj-1")
		res.Attributes().PutStr(string(conventions.K8SClusterNameKey), "cluster-1")

		refs := d.EntityRefs(res)
		require.Len(t, refs, 2)
		assert.Equal(t, internal.EntityTypeK8sCluster, refs[1].Type)
		assert.Equal(t, []string{string(conventions.K8SClusterNameKey)}, refs[1].IDKeys)
		assert.Equal(t, []string{internal.EntityTypeCloudAccount}, refs[1].IDContextTypeCandidates)
	})

	t.Run("not on gcp", func(t *testing.T) {
		assert.Empty(t, d.EntityRefs(pcommon.NewResource()))
	})
}
