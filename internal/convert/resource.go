// Package convert turns Crossplane managed-resource documents into
// tree.Resource entries with Terraform types and snake_case attributes.
package convert

import (
	"fmt"
	"regexp"
	"strings"

	parserpb "github.com/infracost/proto/gen/go/infracost/parser"
	"github.com/infracost/proto/gen/go/infracost/tree"

	"github.com/upbound/infracost-parser-crossplane/internal/manifest"
	"github.com/upbound/infracost-parser-crossplane/internal/mappings"
)

const (
	annotationResourceName = "crossplane.io/composition-resource-name"
	labelComposite         = "crossplane.io/composite"
)

// Resource converts a managed-resource document (already classified and
// looked up) into a tree.Resource. filename is used for source ranges;
// defaultRegion (may be "") fills in when the manifest carries no region.
func Resource(d manifest.Doc, info mappings.Info, filename, defaultRegion string) *tree.Resource {
	attrs := deepMerge(d.InitProvider(), d.ForProvider())

	// The pricing plugins route on the provider-internal type calibrated by
	// gen-typemap. Without it the resource cannot be priced; fall back to the
	// Terraform type and mark it unsupported.
	treeType := info.InternalType
	supported := true
	if treeType == "" {
		treeType = info.TFType
		supported = false
	}

	// Calibrated types carry the provider-internal attribute schema; project
	// forProvider through it. Uncalibrated types pass snake_case Terraform
	// attributes through unchanged.
	attributes := attributesObject(attrs, "spec.forProvider")
	if len(info.Attrs) > 0 {
		attributes = projectAttributes(attrs, info.Attrs)
	}

	name := resourceName(d)
	res := &tree.Resource{
		Id:          fmt.Sprintf("%s/%s/%s", d.Group, d.Kind, name),
		Type:        treeType,
		IsSupported: supported,
		// The official terraform parser sets flags=1 on parsed resources;
		// mirror it so downstream consumers treat ours the same way.
		Flags:      1,
		Attributes: attributes,
		Definition: &tree.Definition{
			ResourceType: info.TFType,
			Source: &parserpb.SourceRange{
				Filename:  filename,
				StartLine: int64(d.StartLine),
				EndLine:   int64(d.EndLine),
			},
			Address: &parserpb.Address{Segments: []*parserpb.Segment{
				{Value: info.TFType},
				{Value: sanitizeAddress(name)},
			}},
		},
	}

	res.Region = region(attrs, info.ProviderKey)
	if res.Region == "" && defaultRegion != "" {
		res.Region = defaultRegion
		res.RegionIsSynthetic = true
	}

	if tags, ok := attrs["tags"].(map[string]any); ok {
		res.SupportsTags = true
		for _, k := range sortedKeys(tags) {
			key, val := k, fmt.Sprintf("%v", tags[k])
			res.Tags = append(res.Tags, &tree.Tag{
				Key:   &tree.Value{Value: &tree.Value_StringValue{StringValue: key}},
				Value: &tree.Value{Value: &tree.Value_StringValue{StringValue: val}},
			})
		}
	}

	return res
}

// resourceName derives a stable, human-meaningful name. Rendered manifests
// usually carry metadata.generateName plus the composition-resource-name
// annotation instead of a concrete metadata.name.
func resourceName(d manifest.Doc) string {
	composite := d.Label(labelComposite)
	if n := d.Annotation(annotationResourceName); n != "" {
		if composite != "" {
			return composite + "/" + n
		}
		return n
	}
	if n := d.Name(); n != "" {
		return n
	}
	return strings.TrimSuffix(d.GenerateName(), "-")
}

func region(attrs map[string]any, providerKey string) string {
	switch providerKey {
	case "aws":
		s, _ := attrs["region"].(string)
		return s
	case "google":
		if s, _ := attrs["region"].(string); s != "" {
			return s
		}
		// derive region from zone: us-central1-a -> us-central1
		if z, _ := attrs["zone"].(string); z != "" {
			if i := strings.LastIndex(z, "-"); i > 0 {
				return z[:i]
			}
		}
		return ""
	case "azure":
		// normalize "West Europe" -> "westeurope" (azurerm slug form)
		s, _ := attrs["location"].(string)
		return strings.ToLower(strings.ReplaceAll(s, " ", ""))
	default:
		return ""
	}
}

var addressUnsafe = regexp.MustCompile(`[^a-zA-Z0-9_-]`)

func sanitizeAddress(name string) string {
	return addressUnsafe.ReplaceAllString(name, "-")
}
