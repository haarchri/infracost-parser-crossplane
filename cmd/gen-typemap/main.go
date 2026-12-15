// gen-typemap calibrates the provider-internal resource registry by running
// the official Infracost terraform parser plugin over synthetic Terraform
// configs and recording, for each Terraform resource type:
//
//   - the tree bucket the parser puts it in (provider key, service key,
//     internal `type` string) -> zz_<provider>_typemap_generated.go
//   - the internal attribute schema (internal key, Terraform source path,
//     value kind) and, for enum-kinded attributes, the string -> enum int
//     mapping probed from a candidate corpus -> zz_<provider>_attrmap_generated.go
//
// The Infracost provider plugins route pricing on the internal type and read
// the internal attribute keys/kinds, not the Terraform names.
//
// Usage:
//
//	go run ./cmd/gen-typemap -provider aws
//	go run ./cmd/gen-typemap -provider azure
//	go run ./cmd/gen-typemap -provider gcp
package main

import (
	"bytes"
	"context"
	"flag"
	"fmt"
	"go/format"
	"log"
	"os"
	"os/exec"
	"path/filepath"
	"sort"
	"strings"

	goplugin "github.com/hashicorp/go-plugin"
	optionspb "github.com/infracost/proto/gen/go/infracost/parser/options"
	pluginpb "github.com/infracost/proto/gen/go/infracost/plugin"
	treepb "github.com/infracost/proto/gen/go/infracost/tree"
	"google.golang.org/grpc"

	"github.com/upbound/infracost-parser-crossplane/internal/mappings"
)

const batchSize = 100

type providerSpec struct {
	// familyKey selects the GVK table via mappings.TFTypesFor.
	familyKey string
	// providerBlock heads the synthetic Terraform config.
	providerBlock string
	// typemapVar / attrmapVar are the Go map variables emitted.
	typemapVar string
	attrmapVar string
	typemapOut string
	attrmapOut string
}

var providers = map[string]providerSpec{
	"aws": {
		familyKey:     "aws",
		providerBlock: "provider \"aws\" {\n  region = \"us-east-1\"\n}\n\n",
		typemapVar:    "awsTypeMap",
		attrmapVar:    "awsAttrMap",
		typemapOut:    "internal/mappings/zz_aws_typemap_generated.go",
		attrmapOut:    "internal/mappings/zz_aws_attrmap_generated.go",
	},
	"azure": {
		familyKey:     "azure",
		providerBlock: "provider \"azurerm\" {\n  features {}\n}\n\n",
		typemapVar:    "azureTypeMap",
		attrmapVar:    "azureAttrMap",
		typemapOut:    "internal/mappings/zz_azure_typemap_generated.go",
		attrmapOut:    "internal/mappings/zz_azure_attrmap_generated.go",
	},
	"gcp": {
		familyKey:     "google",
		providerBlock: "provider \"google\" {\n  project = \"gen-typemap\"\n  region  = \"us-central1\"\n}\n\n",
		typemapVar:    "gcpTypeMap",
		attrmapVar:    "gcpAttrMap",
		typemapOut:    "internal/mappings/zz_gcp_typemap_generated.go",
		attrmapOut:    "internal/mappings/zz_gcp_attrmap_generated.go",
	},
}

var handshake = goplugin.HandshakeConfig{
	ProtocolVersion:  1,
	MagicCookieKey:   "INFRACOST_PLUGIN",
	MagicCookieValue: "de8c7e96-497c-4168-80c4-fc875c8ce764",
}

type probePlugin struct {
	goplugin.NetRPCUnsupportedPlugin
}

func (p *probePlugin) GRPCServer(_ *goplugin.GRPCBroker, _ *grpc.Server) error {
	return fmt.Errorf("not implemented")
}

func (p *probePlugin) GRPCClient(_ context.Context, _ *goplugin.GRPCBroker, c *grpc.ClientConn) (any, error) {
	return pluginpb.NewParserServiceClient(c), nil
}

func main() {
	defaultParser := filepath.Join(os.Getenv("HOME"), "Library/Caches/infracost/plugins/infracost-parser-terraform")
	providerName := flag.String("provider", "", "provider to calibrate (aws, azure, gcp)")
	parserBin := flag.String("parser", defaultParser, "path to the official infracost terraform parser plugin binary")
	flag.Parse()

	spec, ok := providers[*providerName]
	if !ok {
		log.Fatalf("unknown provider %q (want aws, azure, or gcp)", *providerName)
	}

	tfTypes := mappings.TFTypesFor(spec.familyKey)
	sort.Strings(tfTypes)
	log.Printf("calibrating %d terraform types against %s", len(tfTypes), *parserBin)

	// Pass 1: empty resources -> internal type buckets + attribute schemas.
	typemap := map[string]mappings.InternalType{}
	schemas := map[string][]mappings.AttrSpec{}
	for start := 0; start < len(tfTypes); start += batchSize {
		end := min(start+batchSize, len(tfTypes))

		var tf strings.Builder
		tf.WriteString(spec.providerBlock)
		for i, t := range tfTypes[start:end] {
			fmt.Fprintf(&tf, "resource %q \"r%d\" {}\n", t, i)
		}
		resources, err := parseConfig(*parserBin, tf.String())
		if err != nil {
			log.Fatalf("batch %d-%d: %v", start, end, err)
		}
		for _, pr := range resources {
			tfType := pr.res.GetDefinition().GetResourceType()
			if tfType == "" || pr.res.GetType() == "" {
				continue
			}
			typemap[tfType] = mappings.InternalType{
				ProviderKey: pr.providerKey,
				Service:     pr.serviceKey,
				Type:        pr.res.GetType(),
			}
			captureSchema(schemas, pr.res)
		}
		log.Printf("calibrated %d/%d (mapped %d)", end, len(tfTypes), len(typemap))
	}

	var missing []string
	for _, t := range tfTypes {
		if _, ok := typemap[t]; !ok {
			missing = append(missing, t)
		}
	}
	if len(missing) > 0 {
		log.Printf("%d terraform types not recognized by the terraform parser (will stay unsupported): %v", len(missing), missing)
	}

	// Pass 2: probe enum-kinded attributes with candidate values.
	enums := calibrateEnums(*parserBin, spec, collectEnumAttrs(schemas))
	for tfType, specs := range schemas {
		for i, s := range specs {
			if s.Kind == "enum" {
				specs[i].Enum = enums[tfType][s.Key]
			}
		}
	}

	version := parserVersion()
	writeGenerated(spec.typemapOut, renderTypemap(spec, version, typemap))
	writeGenerated(spec.attrmapOut, renderAttrmap(spec, version, schemas))
}

func writeGenerated(path string, render func() ([]byte, error)) {
	code, err := render()
	if err != nil {
		log.Fatalf("render %s: %v", path, err)
	}
	if err := os.WriteFile(path, code, 0o644); err != nil {
		log.Fatalf("write %s: %v", path, err)
	}
	log.Printf("wrote %s", path)
}

// parsedResource pairs a tree resource with the provider/service buckets it
// was found under.
type parsedResource struct {
	providerKey, serviceKey string
	res                     *treepb.Resource
}

// parseConfig runs the official terraform parser plugin over a single
// synthetic main.tf and returns the flattened resources.
func parseConfig(parserBin, mainTF string) ([]parsedResource, error) {
	dir, err := os.MkdirTemp("", "gen-typemap-*")
	if err != nil {
		return nil, err
	}
	defer os.RemoveAll(dir)
	if err := os.WriteFile(filepath.Join(dir, "main.tf"), []byte(mainTF), 0o644); err != nil {
		return nil, err
	}

	client := goplugin.NewClient(&goplugin.ClientConfig{
		HandshakeConfig:  handshake,
		Plugins:          map[string]goplugin.Plugin{"plugin": &probePlugin{}},
		Cmd:              exec.Command(parserBin),
		AllowedProtocols: []goplugin.Protocol{goplugin.ProtocolGRPC},
	})
	defer client.Kill()

	rpcClient, err := client.Client()
	if err != nil {
		return nil, err
	}
	raw, err := rpcClient.Dispense("plugin")
	if err != nil {
		return nil, err
	}
	parser := raw.(pluginpb.ParserServiceClient)

	resp, err := parser.Parse(context.Background(), &pluginpb.ParseRequest{
		Path: dir,
		GenericOptions: &optionspb.GenericOptions{
			ProjectName:        "gen-typemap",
			RepoDirectory:      dir,
			WorkingDirectory:   dir,
			TemporaryDirectory: dir,
			CacheDirectory:     dir,
		},
	})
	if err != nil {
		return nil, err
	}

	var out []parsedResource
	for providerKey, p := range resp.GetTree().GetProviders() {
		for serviceKey, svc := range p.GetServices() {
			for _, r := range svc.GetResources() {
				out = append(out, parsedResource{providerKey: providerKey, serviceKey: serviceKey, res: r})
			}
		}
	}
	return out, nil
}

// parserVersion reads the terraform parser version from `infracost plugin
// list` so the generated headers record the calibration base.
func parserVersion() string {
	out, err := exec.Command("infracost", "plugin", "list").Output()
	if err != nil {
		return "unknown"
	}
	for _, line := range strings.Split(string(out), "\n") {
		fields := strings.Fields(line)
		if len(fields) == 2 && fields[0] == "infracost/terraform" {
			return fields[1]
		}
	}
	return "unknown"
}

func renderTypemap(spec providerSpec, version string, typemap map[string]mappings.InternalType) func() ([]byte, error) {
	return func() ([]byte, error) {
		keys := make([]string, 0, len(typemap))
		for k := range typemap {
			keys = append(keys, k)
		}
		sort.Strings(keys)

		var b bytes.Buffer
		fmt.Fprintf(&b, "// Code generated by gen-typemap from the official infracost terraform parser %s; DO NOT EDIT.\n", version)
		b.WriteString("package mappings\n\n")
		fmt.Fprintf(&b, "// %s maps a Terraform resource type to the provider-internal tree\n", spec.typemapVar)
		b.WriteString("// bucket (provider key, service key, internal type) that the Infracost\n")
		b.WriteString("// provider plugins route pricing on. Regenerate with `make generate-typemap`.\n")
		fmt.Fprintf(&b, "var %s = map[string]InternalType{\n", spec.typemapVar)
		for _, k := range keys {
			it := typemap[k]
			fmt.Fprintf(&b, "\t%q: {ProviderKey: %q, Service: %q, Type: %q},\n", k, it.ProviderKey, it.Service, it.Type)
		}
		b.WriteString("}\n")
		return format.Source(b.Bytes())
	}
}

func renderAttrmap(spec providerSpec, version string, schemas map[string][]mappings.AttrSpec) func() ([]byte, error) {
	return func() ([]byte, error) {
		keys := make([]string, 0, len(schemas))
		for k := range schemas {
			keys = append(keys, k)
		}
		sort.Strings(keys)

		var b bytes.Buffer
		fmt.Fprintf(&b, "// Code generated by gen-typemap from the official infracost terraform parser %s; DO NOT EDIT.\n", version)
		b.WriteString("package mappings\n\n")
		fmt.Fprintf(&b, "// %s maps a Terraform resource type to its calibrated provider-\n", spec.attrmapVar)
		b.WriteString("// internal attribute schema. Regenerate with `make generate-typemap`.\n")
		fmt.Fprintf(&b, "var %s = map[string][]AttrSpec{\n", spec.attrmapVar)
		for _, k := range keys {
			fmt.Fprintf(&b, "\t%q: {\n", k)
			for _, s := range schemas[k] {
				fmt.Fprintf(&b, "\t\t{Key: %q, Source: %q, Kind: %q", s.Key, s.Source, s.Kind)
				if len(s.Enum) > 0 {
					b.WriteString(", Enum: map[string]uint32{")
					values := make([]string, 0, len(s.Enum))
					for v := range s.Enum {
						values = append(values, v)
					}
					sort.Strings(values)
					for i, v := range values {
						if i > 0 {
							b.WriteString(", ")
						}
						fmt.Fprintf(&b, "%q: %d", v, s.Enum[v])
					}
					b.WriteString("}")
				}
				b.WriteString("},\n")
			}
			b.WriteString("\t},\n")
		}
		b.WriteString("}\n")
		return format.Source(b.Bytes())
	}
}
