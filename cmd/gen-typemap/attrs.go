package main

import (
	"fmt"
	"log"
	"regexp"
	"sort"
	"strings"

	treepb "github.com/infracost/proto/gen/go/infracost/tree"

	"github.com/upbound/infracost-parser-crossplane/internal/mappings"
)

// valueFlagReal is the flag the parser sets on attribute values that come
// from real configuration (as opposed to absent/defaulted ones).
const valueFlagReal = 1

// captureSchema records the internal attribute schema of a parsed resource:
// internal key, Terraform-side source path, and value kind. Computed entries
// (no source field) are skipped — the provider derives them itself.
func captureSchema(schemas map[string][]mappings.AttrSpec, res *treepb.Resource) {
	tfType := res.GetDefinition().GetResourceType()
	if tfType == "" {
		return
	}
	if _, seen := schemas[tfType]; seen {
		return
	}
	var specs []mappings.AttrSpec
	for key, val := range res.GetAttributes().GetEntries() {
		source := val.GetSourceFieldName()
		if source == "" {
			continue
		}
		kind := kindOf(val)
		if kind == "" {
			continue
		}
		specs = append(specs, mappings.AttrSpec{Key: key, Source: source, Kind: kind})
	}
	sort.Slice(specs, func(i, j int) bool { return specs[i].Key < specs[j].Key })
	schemas[tfType] = specs
}

func kindOf(v *treepb.Value) string {
	switch v.GetValue().(type) {
	case *treepb.Value_StringValue:
		return "string"
	case *treepb.Value_IntValue:
		return "int"
	case *treepb.Value_DoubleValue:
		return "double"
	case *treepb.Value_BoolValue:
		return "bool"
	case *treepb.Value_EnumValue:
		return "enum"
	case *treepb.Value_ListValue:
		return "list"
	default:
		return ""
	}
}

// enumAttr identifies one enum-kinded attribute of one Terraform type.
type enumAttr struct {
	tfType, key, source string
}

func collectEnumAttrs(schemas map[string][]mappings.AttrSpec) []enumAttr {
	var out []enumAttr
	for tfType, specs := range schemas {
		for _, s := range specs {
			if s.Kind == "enum" {
				out = append(out, enumAttr{tfType: tfType, key: s.Key, source: s.Source})
			}
		}
	}
	sort.Slice(out, func(i, j int) bool {
		if out[i].tfType != out[j].tfType {
			return out[i].tfType < out[j].tfType
		}
		return out[i].key < out[j].key
	})
	return out
}

// sentinel is an invalid enum string; whatever enum int the parser maps it to
// is the "unknown value" bucket, and candidates landing there are dropped
// (omitting the attribute yields the same provider behaviour).
const sentinel = "zz-gen-typemap-sentinel"

// enumCorpus picks candidate strings for an enum attribute by name category,
// falling back to the generic corpus. The corpora only need to cover values
// users realistically write; unknown values are omitted at conversion time so
// the provider falls back to its default.
func enumCorpus(key, source string) []string {
	name := strings.ToLower(key + " " + source)
	var out []string
	for _, c := range corpora {
		if c.match.MatchString(name) {
			out = append(out, c.values...)
		}
	}
	if len(out) == 0 {
		out = genericCorpus
	}
	return out
}

var corpora = []struct {
	match  *regexp.Regexp
	values []string
}{
	{regexp.MustCompile(`engine`), []string{
		"aurora", "aurora-mysql", "aurora-postgresql", "mysql", "postgres", "mariadb",
		"oracle-ee", "oracle-se2", "oracle-se2-cdb", "oracle-ee-cdb",
		"sqlserver-ee", "sqlserver-se", "sqlserver-ex", "sqlserver-web",
		"redis", "valkey", "memcached", "ActiveMQ", "RabbitMQ",
	}},
	{regexp.MustCompile(`storage_type|disk_type|volume_type|storage_account|backup_storage|account_replication`), []string{
		"standard", "gp2", "gp3", "io1", "io2", "st1", "sc1", "magnetic", "aurora-iopt1",
		"pd-standard", "pd-balanced", "pd-ssd", "pd-extreme", "hyperdisk-balanced", "local-ssd",
		"PD_SSD", "PD_HDD",
		"Standard_LRS", "StandardSSD_LRS", "StandardSSD_ZRS", "Premium_LRS", "Premium_ZRS",
		"PremiumV2_LRS", "UltraSSD_LRS",
		"LRS", "ZRS", "GRS", "RAGRS", "GZRS", "RAGZRS",
		"Geo", "Local", "Zone", "GeoZone",
		"io2-block-express", "standardssd", "premiumssd",
	}},
	{regexp.MustCompile(`license`), []string{
		"license-included", "bring-your-own-license", "general-public-license",
		"LicenseIncluded", "BasePrice", "DR", "None",
	}},
	{regexp.MustCompile(`availability`), []string{"REGIONAL", "ZONAL", "regional", "zonal"}},
	{regexp.MustCompile(`tier|sku|edition|support_type|class|mode|family`), []string{
		"standard", "premium", "basic", "enterprise", "free", "shared", "dynamic",
		"Standard", "Premium", "Basic", "Enterprise", "Free", "Shared", "Dynamic", "Developer",
		"STANDARD", "PREMIUM", "BASIC", "ENTERPRISE", "STANDARD_HA", "EXTENDED",
		"GeneralPurpose", "BusinessCritical", "Hyperscale", "Serverless",
		"GP_Gen5_2", "BC_Gen5_2", "ElasticPremium", "WorkflowStandard",
		"Y1", "EP1", "B1", "S1", "P1v2", "P1v3", "WAF_v2", "Standard_v2",
		"Standard_AzureFrontDoor", "Premium_AzureFrontDoor",
		"Consumption", "Isolated", "IsolatedV2",
		"ENTERPRISE_PLUS", "CLOUD", "intranode-visibility",
		"generalpurpose", "memoryoptimized", "burstable",
		"ON_DEMAND", "PROVISIONED", "PAY_PER_REQUEST",
	}},
	{regexp.MustCompile(`type`), []string{
		"application", "network", "gateway", "classic",
		"EXTERNAL", "INTERNAL", "external", "internal",
		"ipsec.1", "ipip", "gre",
		"PAY_PER_REQUEST", "PROVISIONED", "ON_DEMAND",
		"t2", "t3", "t4g", "io1", "io2", "gp2", "gp3", "st1", "sc1", "standard",
		"pd-standard", "pd-balanced", "pd-ssd", "pd-extreme", "hyperdisk-balanced", "local-ssd",
		"PD_SSD", "PD_HDD",
		"Static", "Dynamic", "Standard", "Basic", "Premium", "Regional", "Global",
		"NAT", "Vpn", "ExpressRoute",
	}},
}

var genericCorpus = []string{
	"standard", "premium", "basic", "enterprise",
	"Standard", "Premium", "Basic", "Enabled", "Disabled",
	"STANDARD", "PREMIUM", "BASIC", "ENABLED", "DISABLED", "ON", "OFF",
	"true", "false", "yes", "no",
}

// calibrateEnums probes every enum attribute with its candidate corpus plus
// the sentinel, parsing batches of single-attribute resources, and returns
// tfType -> key -> (candidate -> enum int).
func calibrateEnums(parserBin string, spec providerSpec, attrs []enumAttr) map[string]map[string]map[string]uint32 {
	type probe struct {
		attr  enumAttr
		value string
	}
	var probes []probe
	for _, a := range attrs {
		probes = append(probes, probe{attr: a, value: sentinel})
		for _, v := range enumCorpus(a.key, a.source) {
			probes = append(probes, probe{attr: a, value: v})
		}
	}
	log.Printf("calibrating %d enum attributes with %d probes", len(attrs), len(probes))

	// raw[attr][candidate] = enum observed (including the sentinel).
	raw := map[enumAttr]map[string]uint32{}
	for start := 0; start < len(probes); start += batchSize {
		end := min(start+batchSize, len(probes))
		batch := probes[start:end]

		var tf strings.Builder
		tf.WriteString(spec.providerBlock)
		for i, p := range batch {
			tf.WriteString(hclResource(p.attr.tfType, fmt.Sprintf("r%d", i), p.attr.source, p.value))
		}
		resources, err := parseConfig(parserBin, tf.String())
		if err != nil {
			log.Fatalf("enum batch %d-%d: %v", start, end, err)
		}
		for _, pr := range resources {
			res := pr.res
			label := resourceLabel(res)
			var idx int
			if _, err := fmt.Sscanf(label, "r%d", &idx); err != nil || idx < 0 || idx >= len(batch) {
				continue
			}
			p := batch[idx]
			entry := res.GetAttributes().GetEntries()[p.attr.key]
			if entry == nil || entry.GetFlags() != valueFlagReal {
				continue
			}
			ev, ok := entry.GetValue().(*treepb.Value_EnumValue)
			if !ok {
				continue
			}
			if raw[p.attr] == nil {
				raw[p.attr] = map[string]uint32{}
			}
			raw[p.attr][p.value] = ev.EnumValue
		}
		log.Printf("enum probes %d/%d", end, len(probes))
	}

	// Drop candidates that landed in the same bucket as the sentinel:
	// omitting the attribute gives the provider the same (default) value.
	out := map[string]map[string]map[string]uint32{}
	for attr, candidates := range raw {
		unknown, hasSentinel := candidates[sentinel]
		m := map[string]uint32{}
		for value, enum := range candidates {
			if value == sentinel || (hasSentinel && enum == unknown) {
				continue
			}
			m[value] = enum
		}
		if len(m) == 0 {
			continue
		}
		if out[attr.tfType] == nil {
			out[attr.tfType] = map[string]map[string]uint32{}
		}
		out[attr.tfType][attr.key] = m
	}
	return out
}

func resourceLabel(res *treepb.Resource) string {
	segs := res.GetDefinition().GetAddress().GetSegments()
	if len(segs) != 2 {
		return ""
	}
	return segs[1].GetValue()
}

// hclResource renders a resource block that sets exactly one attribute at
// the given source path, e.g. "settings[0].disk_type" ->
//
//	resource "T" "r0" {
//	  settings {
//	    disk_type = "v"
//	  }
//	}
func hclResource(tfType, label, source, value string) string {
	segs := strings.Split(source, ".")
	for i, s := range segs {
		if idx := strings.IndexByte(s, '['); idx >= 0 {
			segs[i] = s[:idx]
		}
	}
	var b strings.Builder
	fmt.Fprintf(&b, "resource %q %q {\n", tfType, label)
	indent := "  "
	for _, s := range segs[:len(segs)-1] {
		fmt.Fprintf(&b, "%s%s {\n", indent, s)
		indent += "  "
	}
	fmt.Fprintf(&b, "%s%s = %q\n", indent, segs[len(segs)-1], value)
	for len(indent) > 0 {
		indent = indent[:len(indent)-2]
		fmt.Fprintf(&b, "%s}\n", indent)
	}
	return b.String()
}
