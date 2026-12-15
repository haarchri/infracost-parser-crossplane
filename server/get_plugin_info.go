package server

import (
	"context"

	pluginpb "github.com/infracost/proto/gen/go/infracost/plugin"
)

// version is set at build time:
//
//	go build -ldflags "-X github.com/upbound/infracost-parser-crossplane/server.version=$(git describe --tags)"
var version = "dev"

func (s *Server) GetPluginInfo(_ context.Context, _ *pluginpb.GetPluginInfoRequest) (*pluginpb.GetPluginInfoResponse, error) {
	trace("GetPluginInfo")
	return &pluginpb.GetPluginInfoResponse{
		Name:        "upbound/crossplane",
		Version:     version,
		Description: "Parses pre-rendered Crossplane manifests (crossplane composition render / up composition render output) into priceable Terraform-typed resources",
		Url:         "https://github.com/upbound/infracost-parser-crossplane",
		Author:      "upbound",
		Type:        pluginpb.PluginType_PARSER,
	}, nil
}
