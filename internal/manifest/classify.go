package manifest

import (
	"strings"

	"github.com/upbound/infracost-parser-crossplane/internal/mappings"
)

// Class buckets a rendered document for the Parse pipeline.
type Class int

const (
	// ClassManaged is a managed resource whose GVK is in the mapping tables.
	ClassManaged Class = iota
	// ClassUnknownManaged looks like a managed resource (known provider
	// family, or carries spec.forProvider) but its GVK is not mapped.
	ClassUnknownManaged
	// ClassCrossplane is Crossplane machinery: XRs/claims, Compositions,
	// XRDs, ProviderConfigs, packages, provider-kubernetes Objects,
	// provider-helm Releases.
	ClassCrossplane
	// ClassOther is everything else (plain Kubernetes documents).
	ClassOther
)

// crossplaneGroupSuffixes identify Crossplane machinery documents that are
// never priceable. Composite resources (XRs) rendered by user platform APIs
// (e.g. aws.platform.upbound.io) don't match these; they land in ClassOther,
// which is skipped the same way.
var crossplaneGroupSuffixes = []string{
	".crossplane.io", // apiextensions, pkg, kubernetes, helm, ...
}

// Classify buckets a document. The skip category (for diagnostics counting)
// is the Class itself.
func Classify(d Doc) Class {
	if d.APIVersion == "" || d.Kind == "" {
		return ClassOther
	}
	if mappings.IsManagedResourceGroup(d.Group) {
		if _, ok := mappings.Lookup(d.Group, d.Kind); ok {
			return ClassManaged
		}
		return ClassUnknownManaged
	}
	for _, suffix := range crossplaneGroupSuffixes {
		if strings.HasSuffix(d.Group, suffix) {
			return ClassCrossplane
		}
	}
	if d.ForProvider() != nil {
		// A managed resource from a provider family we don't have tables
		// for (e.g. GCP before its table is generated).
		return ClassUnknownManaged
	}
	return ClassOther
}
