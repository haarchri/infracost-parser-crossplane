// provider-probe is a development tool that runs this repo's parser plugin
// logic on a rendered manifest, feeds the resulting cost tree into a real
// Infracost provider plugin (e.g. infracost-provider-aws), and prints the
// priced output. It isolates the parser→provider contract from the CLI.
//
// Usage:
//
//	INFRACOST_API_KEY=... go run ./cmd/provider-probe <provider-binary> <rendered.yaml>
package main

import (
	"context"
	"fmt"
	"log"
	"os"
	"os/exec"
	"path/filepath"

	goplugin "github.com/hashicorp/go-plugin"
	pluginpb "github.com/infracost/proto/gen/go/infracost/plugin"
	providerpb "github.com/infracost/proto/gen/go/infracost/provider"
	treepb "github.com/infracost/proto/gen/go/infracost/tree"
	"google.golang.org/grpc"
	"google.golang.org/protobuf/encoding/protojson"

	"github.com/upbound/infracost-parser-crossplane/server"
)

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
	return pluginpb.NewProviderServiceClient(c), nil
}

func main() {
	if len(os.Args) != 3 {
		log.Fatal("usage: provider-probe <provider-binary> <rendered.yaml>")
	}
	providerBin, manifestPath := os.Args[1], os.Args[2]

	absPath, err := filepath.Abs(manifestPath)
	if err != nil {
		log.Fatal(err)
	}

	// Run our parser logic in-process.
	parseResp, err := server.New().Parse(context.Background(), &pluginpb.ParseRequest{Path: absPath})
	if err != nil {
		log.Fatalf("parse: %v", err)
	}
	// Experiment: mimic the official terraform parser's flag bits (resource
	// flags=1, real-value flags=1) to see whether the provider requires them.
	if os.Getenv("PROBE_SET_FLAGS") != "" {
		for _, p := range parseResp.GetTree().GetProviders() {
			for _, svc := range p.GetServices() {
				for _, r := range svc.GetResources() {
					r.Flags = 1
					setValueFlags(r.GetAttributes())
				}
			}
		}
	}
	// Experiment: use the provider-internal type name observed in the official
	// terraform parser's tree ("instances" for aws_instance in service ec2).
	if os.Getenv("PROBE_INTERNAL_TYPE") != "" {
		for _, p := range parseResp.GetTree().GetProviders() {
			for _, svc := range p.GetServices() {
				for _, r := range svc.GetResources() {
					if r.GetType() == "aws_instance" {
						r.Type = "instances"
					}
				}
			}
		}
	}

	treeJSON, _ := protojson.MarshalOptions{Multiline: true}.Marshal(parseResp)
	fmt.Printf("=== parser output ===\n%s\n", treeJSON)

	// Feed the tree to the real provider plugin.
	client := goplugin.NewClient(&goplugin.ClientConfig{
		HandshakeConfig:  handshake,
		Plugins:          map[string]goplugin.Plugin{"plugin": &probePlugin{}},
		Cmd:              exec.Command(providerBin),
		AllowedProtocols: []goplugin.Protocol{goplugin.ProtocolGRPC},
	})
	defer client.Kill()

	rpcClient, err := client.Client()
	if err != nil {
		log.Fatalf("client: %v", err)
	}
	raw, err := rpcClient.Dispense("plugin")
	if err != nil {
		log.Fatalf("dispense: %v", err)
	}
	provider := raw.(pluginpb.ProviderServiceClient)

	resp, err := provider.Process(context.Background(), &pluginpb.ProcessRequest{
		Input: &providerpb.TreeInput{
			Tree:         parseResp.GetTree(),
			AbsolutePath: absPath,
			ProjectInfo:  &providerpb.ProjectInfo{Name: "provider-probe"},
			Features:     &providerpb.Features{EnablePriceLookups: true},
			Settings:     &providerpb.Settings{Currency: "USD"},
			Infracost: &providerpb.Infracost{
				ApiKey:             os.Getenv("INFRACOST_API_KEY"),
				PricingApiEndpoint: "https://pricing.api.infracost.io",
			},
		},
	})
	if err != nil {
		log.Fatalf("provider Process: %v", err)
	}

	outJSON, _ := protojson.MarshalOptions{Multiline: true}.Marshal(resp)
	fmt.Printf("=== provider output ===\n%s\n", outJSON)
}

func setValueFlags(obj *treepb.ValueObject) {
	if obj == nil {
		return
	}
	for _, v := range obj.GetEntries() {
		setFlagsOnValue(v)
	}
}

func setFlagsOnValue(v *treepb.Value) {
	if v == nil {
		return
	}
	v.Flags = 1
	switch x := v.GetValue().(type) {
	case *treepb.Value_ListValue:
		for _, item := range x.ListValue.GetValues() {
			setFlagsOnValue(item)
		}
	case *treepb.Value_ObjectValue:
		setValueFlags(x.ObjectValue)
	}
}
