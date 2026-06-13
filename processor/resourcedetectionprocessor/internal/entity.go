// Copyright The OpenTelemetry Authors
// SPDX-License-Identifier: Apache-2.0

package internal // import "github.com/open-telemetry/opentelemetry-collector-contrib/processor/resourcedetectionprocessor/internal"

import (
	"sort"

	"go.opentelemetry.io/collector/pdata/pcommon"
	xentity "go.opentelemetry.io/collector/pdata/xpdata/entity"
	"go.uber.org/zap"
)

// Entity types emitted by detectors. Semantic conventions for entities are
// still in development; these names follow the current entities draft.
const (
	EntityTypeHost         = "host"
	EntityTypeK8sCluster   = "k8s.cluster"
	EntityTypeK8sNode      = "k8s.node"
	EntityTypeCloudAccount = "cloud.account"
)

// EntityRef describes an entity contributed by a detector. The identifying and
// descriptive attributes are referenced by key and must be present in the
// resource returned by the same detector.
type EntityRef struct {
	// SchemaURL of the semantic conventions defining the entity.
	SchemaURL string
	// Type of the entity, e.g. "host" or "k8s.node". At most one entity of a
	// given type can be present on a resource.
	Type string
	// IDKeys are the resource attribute keys that identify the entity.
	IDKeys []string
	// DescriptionKeys are the resource attribute keys that describe the entity
	// without identifying it.
	DescriptionKeys []string
	// IDContextTypeCandidates lists, in priority order, the entity types that
	// can establish the uniqueness context of this entity's ID, as defined by
	// the entity's semantic conventions.
	//
	// Detectors declare candidates instead of setting the context type
	// directly because the context entity is usually produced by a different
	// detector: which one (if any) is present on the final resource depends on
	// the user's detector configuration and on what each detector finds at
	// runtime. The actual id_context_type is resolved by the provider after
	// all detectors have run, against the full set of detected entities, so
	// the result does not depend on the order in which detectors are
	// configured or finish.
	//
	// Must be empty for entities with globally unique IDs.
	IDContextTypeCandidates []string

	// idContextType is the resolved context type. Populated by
	// resolveEntityRefs, empty until then.
	idContextType string
}

// EntityDetector is an optional interface that detectors implement to declare
// the entities their detected resource attributes belong to. EntityRefs is
// called by the provider after a successful Detect with the resource that
// Detect returned; implementations should derive the refs from the attributes
// actually present in it.
type EntityDetector interface {
	Detector
	EntityRefs(resource pcommon.Resource) []EntityRef
}

// resolveEntityRefs merges entity refs collected from individual detectors and
// resolves the ID context type of every entity against the full set of
// detected entities.
//
// refs must be ordered by detector precedence (the configured detector order):
// when two detectors declare an entity of the same type, the declaration of
// the earlier detector wins, mirroring the precedence rule used for resource
// attributes. Everything else is order-independent: a candidate context type
// is selected purely on whether an entity of that type is present in the
// merged set, no matter which detector produced it or when.
func resolveEntityRefs(refs []EntityRef, logger *zap.Logger) []EntityRef {
	merged := make([]EntityRef, 0, len(refs))
	byType := make(map[string]int, len(refs))
	for _, ref := range refs {
		if ref.Type == "" || len(ref.IDKeys) == 0 {
			logger.Warn("skipping entity ref without type or id keys", zap.String("type", ref.Type))
			continue
		}
		i, ok := byType[ref.Type]
		if !ok {
			byType[ref.Type] = len(merged)
			merged = append(merged, ref)
			continue
		}
		// Same entity type from a lower-precedence detector: the first
		// declaration keeps the identity (id keys and context candidates),
		// description keys are unioned.
		merged[i].DescriptionKeys = unionKeys(merged[i].DescriptionKeys, ref.DescriptionKeys)
	}

	// Pick for each entity the first candidate context type that is actually
	// present in the merged set. This is the step that makes the context type
	// independent of detector ordering: presence in the set is the only
	// criterion, and the set is complete by now.
	for i := range merged {
		for _, candidate := range merged[i].IDContextTypeCandidates {
			if _, ok := byType[candidate]; ok && candidate != merged[i].Type {
				merged[i].idContextType = candidate
				break
			}
		}
	}

	breakContextCycles(merged, byType, logger)
	return merged
}

// breakContextCycles clears the resolved context type on entities that close a
// context chain cycle (e.g. A->B->A, possible only through conflicting
// detector declarations). Receivers compose an entity's global identity by
// walking the context chain, so a cycle must never be emitted. Entities are
// visited in lexicographic type order to keep the outcome deterministic.
func breakContextCycles(refs []EntityRef, byType map[string]int, logger *zap.Logger) {
	types := make([]string, 0, len(refs))
	for t := range byType {
		types = append(types, t)
	}
	sort.Strings(types)

	for _, t := range types {
		visited := map[string]bool{}
		i := byType[t]
		for refs[i].idContextType != "" {
			if visited[refs[i].Type] {
				logger.Warn("entity ID context chain forms a cycle, dropping context",
					zap.String("entity.type", refs[i].Type),
					zap.String("entity.id_context_type", refs[i].idContextType))
				refs[i].idContextType = ""
				break
			}
			visited[refs[i].Type] = true
			next, ok := byType[refs[i].idContextType]
			if !ok {
				break
			}
			i = next
		}
	}
}

// attachEntityRefs records the resolved entity refs on the resource. ID keys
// that are not present in the resource attributes (e.g. disabled via the
// detector's resource_attributes config) invalidate the entity; description
// keys are filtered silently.
func attachEntityRefs(res pcommon.Resource, refs []EntityRef, logger *zap.Logger) {
	attrs := res.Attributes()
	entityRefs := xentity.ResourceEntityRefs(res)
	for _, ref := range refs {
		if !hasAllKeys(attrs, ref.IDKeys) {
			logger.Warn("skipping entity ref: some id keys are missing in the detected resource",
				zap.String("entity.type", ref.Type), zap.Strings("entity.id_keys", ref.IDKeys))
			continue
		}
		er := entityRefs.AppendEmpty()
		er.SetSchemaUrl(ref.SchemaURL)
		er.SetType(ref.Type)
		er.IdKeys().FromRaw(ref.IDKeys)
		for _, k := range ref.DescriptionKeys {
			if _, ok := attrs.Get(k); ok {
				er.DescriptionKeys().Append(k)
			}
		}
		er.SetIdContextType(ref.idContextType)
	}
}

// MergeEntityRefs copies entity refs from one resource to another, mirroring
// MergeResource semantics for entities: an entity type already present in the
// destination is kept as is, and a copied entity is dropped if any of its id
// keys is missing from the destination attributes (which can happen only if
// the resource attributes were not merged beforehand).
func MergeEntityRefs(to, from pcommon.Resource) {
	fromRefs := xentity.ResourceEntityRefs(from)
	if fromRefs.Len() == 0 {
		return
	}
	toRefs := xentity.ResourceEntityRefs(to)
	existing := make(map[string]bool, toRefs.Len())
	for i := 0; i < toRefs.Len(); i++ {
		existing[toRefs.At(i).Type()] = true
	}
	for i := 0; i < fromRefs.Len(); i++ {
		ref := fromRefs.At(i)
		if existing[ref.Type()] || !hasAllKeys(to.Attributes(), ref.IdKeys().AsRaw()) {
			continue
		}
		ref.CopyTo(toRefs.AppendEmpty())
	}
}

func hasAllKeys(attrs pcommon.Map, keys []string) bool {
	for _, k := range keys {
		if _, ok := attrs.Get(k); !ok {
			return false
		}
	}
	return true
}

func unionKeys(a, b []string) []string {
	seen := make(map[string]bool, len(a))
	for _, k := range a {
		seen[k] = true
	}
	for _, k := range b {
		if !seen[k] {
			seen[k] = true
			a = append(a, k)
		}
	}
	return a
}
