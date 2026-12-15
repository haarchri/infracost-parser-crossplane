package server

import (
	"context"
	"testing"

	pluginpb "github.com/infracost/proto/gen/go/infracost/plugin"
)

func TestGetPluginInfo(t *testing.T) {
	resp, err := newTestClients(t).Plugin.GetPluginInfo(context.Background(), &pluginpb.GetPluginInfoRequest{})
	if err != nil {
		t.Fatalf("GetPluginInfo: %v", err)
	}
	if got, want := resp.GetName(), "upbound/crossplane"; got != want {
		t.Errorf("name = %q, want %q", got, want)
	}
	if got, want := resp.GetType(), pluginpb.PluginType_PARSER; got != want {
		t.Errorf("type = %v, want %v", got, want)
	}
	if resp.GetVersion() == "" {
		t.Error("version is empty")
	}
}
