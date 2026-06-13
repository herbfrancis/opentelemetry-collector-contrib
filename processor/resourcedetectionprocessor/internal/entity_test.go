// Copyright The OpenTelemetry Authors
// SPDX-License-Identifier: Apache-2.0

package internal

import (
	"context"
	"fmt"
	"net/http"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"go.opentelemetry.io/collector/pdata/pcommon"
	xentity "go.opentelemetry.io/collector/pdata/xpdata/entity"
	"go.opentelemetry.io/collector/processor"
	"go.opentelemetry.io/collector/processor/processortest"
	"go.uber.org/zap"

	"github.com/open-telemetry/opentelemetry-collector-contrib/processor/resourcedetectionprocessor/internal/metadata"
)

func TestResolveEntityRefs(t *testing.T) {
	tests := []struct {
		name string
		refs []EntityRef
		// want maps entity type to the resolved id context type.
		want map[string]string
	}{
		{
			name: "global entity has no context",
			refs: []EntityRef{
				{Type: "host", IDKeys: []string{"host.id"}},
			},
			want: map[string]string{"host": ""},
		},
		{
			name: "candidate present in the merged set",
			refs: []EntityRef{
				{Type: "k8s.node", IDKeys: []string{"k8s.node.name"}, IDContextTypeCandidates: []string{"k8s.cluster"}},
				{Type: "k8s.cluster", IDKeys: []string{"k8s.cluster.uid"}},
			},
			want: map[string]string{"k8s.node": "k8s.cluster", "k8s.cluster": ""},
		},
		{
			name: "candidate missing from the merged set",
			refs: []EntityRef{
				{Type: "k8s.node", IDKeys: []string{"k8s.node.name"}, IDContextTypeCandidates: []string{"k8s.cluster"}},
			},
			want: map[string]string{"k8s.node": ""},
		},
		{
			name: "first present candidate wins",
			refs: []EntityRef{
				{Type: "process", IDKeys: []string{"process.pid"}, IDContextTypeCandidates: []string{"container", "host"}},
				{Type: "host", IDKeys: []string{"host.id"}},
			},
			want: map[string]string{"process": "host", "host": ""},
		},
		{
			name: "context chain across detectors",
			refs: []EntityRef{
				{Type: "k8s.node", IDKeys: []string{"k8s.node.name"}, IDContextTypeCandidates: []string{"k8s.cluster"}},
				{Type: "k8s.cluster", IDKeys: []string{"k8s.cluster.name"}, IDContextTypeCandidates: []string{"cloud.account"}},
				{Type: "cloud.account", IDKeys: []string{"cloud.account.id"}},
			},
			want: map[string]string{"k8s.node": "k8s.cluster", "k8s.cluster": "cloud.account", "cloud.account": ""},
		},
		{
			name: "same type from two detectors: first declaration wins",
			refs: []EntityRef{
				{Type: "k8s.cluster", IDKeys: []string{"k8s.cluster.uid"}},
				{Type: "k8s.cluster", IDKeys: []string{"k8s.cluster.name"}, IDContextTypeCandidates: []string{"cloud.account"}},
				{Type: "cloud.account", IDKeys: []string{"cloud.account.id"}},
			},
			want: map[string]string{"k8s.cluster": "", "cloud.account": ""},
		},
		{
			name: "cycle is broken deterministically",
			refs: []EntityRef{
				{Type: "a", IDKeys: []string{"a.id"}, IDContextTypeCandidates: []string{"b"}},
				{Type: "b", IDKeys: []string{"b.id"}, IDContextTypeCandidates: []string{"a"}},
			},
			// "a" is visited first (lexicographic order) and walks a->b->a,
			// so the edge of "a" is dropped, leaving b->a intact.
			want: map[string]string{"a": "", "b": "a"},
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			resolved := resolveEntityRefs(tt.refs, zap.NewNop())
			got := map[string]string{}
			for _, ref := range resolved {
				got[ref.Type] = ref.idContextType
			}
			assert.Equal(t, tt.want, got)
		})
	}
}

// TestResolveEntityRefsOrderInvariance is the core property behind the design:
// the resolved ID context types must not depend on the order in which
// detectors are configured or finish, because the context entity is usually
// produced by a different detector than the one declaring the candidate.
func TestResolveEntityRefsOrderInvariance(t *testing.T) {
	// One entity per detector, no same-type conflicts (conflicts are the only
	// place where configured order is intentionally significant).
	refs := []EntityRef{
		{Type: "k8s.node", IDKeys: []string{"k8s.node.name"}, IDContextTypeCandidates: []string{"k8s.cluster"}},
		{Type: "k8s.cluster", IDKeys: []string{"k8s.cluster.name"}, IDContextTypeCandidates: []string{"cloud.account"}},
		{Type: "cloud.account", IDKeys: []string{"cloud.account.id"}},
		{Type: "host", IDKeys: []string{"host.id"}},
	}

	want := map[string]string{
		"k8s.node":      "k8s.cluster",
		"k8s.cluster":   "cloud.account",
		"cloud.account": "",
		"host":          "",
	}

	for _, perm := range permutations(len(refs)) {
		permuted := make([]EntityRef, 0, len(refs))
		for _, i := range perm {
			permuted = append(permuted, refs[i])
		}
		got := map[string]string{}
		for _, ref := range resolveEntityRefs(permuted, zap.NewNop()) {
			got[ref.Type] = ref.idContextType
		}
		assert.Equal(t, want, got, "permutation %v", perm)
	}
}

func permutations(n int) [][]int {
	var res [][]int
	perm := make([]int, n)
	for i := range perm {
		perm[i] = i
	}
	var generate func(k int)
	generate = func(k int) {
		if k == 1 {
			res = append(res, append([]int(nil), perm...))
			return
		}
		for i := 0; i < k; i++ {
			generate(k - 1)
			if k%2 == 0 {
				perm[i], perm[k-1] = perm[k-1], perm[i]
			} else {
				perm[0], perm[k-1] = perm[k-1], perm[0]
			}
		}
	}
	generate(n)
	return res
}

func TestAttachEntityRefs(t *testing.T) {
	res := pcommon.NewResource()
	res.Attributes().PutStr("k8s.node.name", "node-1")
	res.Attributes().PutStr("k8s.cluster.name", "cluster-1")

	refs := []EntityRef{
		{SchemaURL: "https://test", Type: "k8s.node", IDKeys: []string{"k8s.node.name"},
			DescriptionKeys: []string{"k8s.node.label", "k8s.cluster.name"}, idContextType: "k8s.cluster"},
		// id key not present in the resource: dropped.
		{Type: "host", IDKeys: []string{"host.id"}},
	}
	attachEntityRefs(res, refs, zap.NewNop())

	entityRefs := xentity.ResourceEntityRefs(res)
	require.Equal(t, 1, entityRefs.Len())
	ref := entityRefs.At(0)
	assert.Equal(t, "k8s.node", ref.Type())
	assert.Equal(t, "https://test", ref.SchemaUrl())
	assert.Equal(t, []string{"k8s.node.name"}, ref.IdKeys().AsRaw())
	// Missing description keys are filtered silently.
	assert.Equal(t, []string{"k8s.cluster.name"}, ref.DescriptionKeys().AsRaw())
	assert.Equal(t, "k8s.cluster", ref.IdContextType())
}

func TestMergeEntityRefs(t *testing.T) {
	from := pcommon.NewResource()
	from.Attributes().PutStr("k8s.node.name", "node-1")
	from.Attributes().PutStr("host.id", "h-1")
	fromRefs := xentity.ResourceEntityRefs(from)
	nodeRef := fromRefs.AppendEmpty()
	nodeRef.SetType("k8s.node")
	nodeRef.IdKeys().Append("k8s.node.name")
	nodeRef.SetIdContextType("k8s.cluster")
	hostRef := fromRefs.AppendEmpty()
	hostRef.SetType("host")
	hostRef.IdKeys().Append("host.id")

	to := pcommon.NewResource()
	// Simulate the attribute merge that precedes the entity merge, with
	// host.id not making it into the destination.
	to.Attributes().PutStr("k8s.node.name", "node-1")
	existing := xentity.ResourceEntityRefs(to).AppendEmpty()
	existing.SetType("k8s.node")
	existing.IdKeys().Append("k8s.node.name")

	MergeEntityRefs(to, from)

	toRefs := xentity.ResourceEntityRefs(to)
	// k8s.node already exists (kept as is), host is dropped for the missing id key.
	require.Equal(t, 1, toRefs.Len())
	assert.Equal(t, "k8s.node", toRefs.At(0).Type())
	assert.Empty(t, toRefs.At(0).IdContextType())
}

type mockEntityDetector struct {
	res  pcommon.Resource
	refs []EntityRef
}

func (d *mockEntityDetector) Detect(context.Context) (pcommon.Resource, string, error) {
	return d.res, "", nil
}

func (d *mockEntityDetector) EntityRefs(pcommon.Resource) []EntityRef {
	return d.refs
}

// TestDetectResource_EntityRefs runs the full provider flow with entity-aware
// detectors in both configuration orders and asserts that the entities on the
// detected resource are identical.
func TestDetectResource_EntityRefs(t *testing.T) {
	newK8sDetector := func() Detector {
		res := pcommon.NewResource()
		res.Attributes().PutStr("k8s.node.name", "node-1")
		return &mockEntityDetector{res: res, refs: []EntityRef{{
			Type:                    "k8s.node",
			IDKeys:                  []string{"k8s.node.name"},
			IDContextTypeCandidates: []string{"k8s.cluster"},
		}}}
	}
	newCloudDetector := func() Detector {
		res := pcommon.NewResource()
		res.Attributes().PutStr("cloud.account.id", "proj-1")
		res.Attributes().PutStr("k8s.cluster.name", "cluster-1")
		return &mockEntityDetector{res: res, refs: []EntityRef{
			{Type: "cloud.account", IDKeys: []string{"cloud.account.id"}},
			{Type: "k8s.cluster", IDKeys: []string{"k8s.cluster.name"}, IDContextTypeCandidates: []string{"cloud.account"}},
		}}
	}

	for _, order := range [][]string{{"k8s", "cloud"}, {"cloud", "k8s"}} {
		t.Run(fmt.Sprintf("order=%v", order), func(t *testing.T) {
			factories := map[DetectorType]DetectorFactory{
				"k8s": func(processor.Settings, DetectorConfig) (Detector, error) { return newK8sDetector(), nil },
				"cloud": func(processor.Settings, DetectorConfig) (Detector, error) {
					return newCloudDetector(), nil
				},
			}
			types := make([]DetectorType, len(order))
			for i, o := range order {
				types[i] = DetectorType(o)
			}

			p, err := NewProviderFactory(factories).CreateResourceProvider(
				processortest.NewNopSettings(metadata.Type), time.Second, &mockDetectorConfig{}, types...)
			require.NoError(t, err)

			require.NoError(t, p.Refresh(context.Background(), &http.Client{Timeout: time.Second}))
			res, _, err := p.Get(context.Background(), nil)
			require.NoError(t, err)

			got := map[string]string{}
			refs := xentity.ResourceEntityRefs(res)
			for i := 0; i < refs.Len(); i++ {
				got[refs.At(i).Type()] = refs.At(i).IdContextType()
			}
			assert.Equal(t, map[string]string{
				"k8s.node":      "k8s.cluster",
				"k8s.cluster":   "cloud.account",
				"cloud.account": "",
			}, got, "entity context resolution must not depend on detector order")
		})
	}
}
