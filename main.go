// infracost-parser-crossplane is an Infracost parser plugin that reads
// pre-rendered Crossplane manifests (the multi-document YAML produced by
// `crossplane composition render` or `up composition render`) and translates the Upjet
// managed resources in them into Infracost's IaC-agnostic cost tree. The
// managed resources are thin wrappers around Terraform resources, so the
// tree carries Terraform resource types and attributes that the official
// Infracost provider plugins can price directly.
package main

import (
	"context"
	"fmt"

	goplugin "github.com/hashicorp/go-plugin"
	pluginpb "github.com/infracost/proto/gen/go/infracost/plugin"
	"google.golang.org/grpc"

	"github.com/upbound/infracost-parser-crossplane/server"
)

const maxMessageSize = 64 * 1024 * 1024

// handshake is shared by every Infracost plugin, parser and provider alike.
// The CLI identifies the plugin type at runtime via the GetPluginInfo RPC, not
// from the handshake or the binary name, so there is a single magic cookie.
var handshake = goplugin.HandshakeConfig{
	ProtocolVersion:  1,
	MagicCookieKey:   "INFRACOST_PLUGIN",
	MagicCookieValue: "de8c7e96-497c-4168-80c4-fc875c8ce764",
}

func main() {
	goplugin.Serve(&goplugin.ServeConfig{
		HandshakeConfig: handshake,
		Plugins: map[string]goplugin.Plugin{
			// The dispense key is always "plugin".
			"plugin": &crossplanePlugin{},
		},
		GRPCServer: func(opts []grpc.ServerOption) *grpc.Server {
			opts = append(opts,
				grpc.MaxRecvMsgSize(maxMessageSize),
				grpc.MaxSendMsgSize(maxMessageSize),
			)
			return grpc.NewServer(opts...)
		},
	})
}

var (
	_ goplugin.Plugin     = (*crossplanePlugin)(nil)
	_ goplugin.GRPCPlugin = (*crossplanePlugin)(nil)
)

type crossplanePlugin struct {
	goplugin.NetRPCUnsupportedPlugin
}

func (p *crossplanePlugin) GRPCServer(_ *goplugin.GRPCBroker, g *grpc.Server) error {
	s := server.New()
	// Every plugin implements PluginService (identity) plus one of
	// ParserService / ProviderService. Register both on the same server.
	pluginpb.RegisterPluginServiceServer(g, s)
	pluginpb.RegisterParserServiceServer(g, s)
	return nil
}

func (p *crossplanePlugin) GRPCClient(_ context.Context, _ *goplugin.GRPCBroker, _ *grpc.ClientConn) (any, error) {
	return nil, fmt.Errorf("not implemented")
}
