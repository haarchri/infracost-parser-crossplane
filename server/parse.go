package server

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"sort"

	parserpb "github.com/infracost/proto/gen/go/infracost/parser"
	pluginpb "github.com/infracost/proto/gen/go/infracost/plugin"
	"github.com/infracost/proto/gen/go/infracost/tree"

	"github.com/upbound/infracost-parser-crossplane/internal/convert"
	"github.com/upbound/infracost-parser-crossplane/internal/manifest"
	"github.com/upbound/infracost-parser-crossplane/internal/mappings"
	"github.com/upbound/infracost-parser-crossplane/options"
)

func (s *Server) Parse(_ context.Context, req *pluginpb.ParseRequest) (*pluginpb.ParseResponse, error) {
	trace("Parse path=%s", req.GetPath())
	if req.GetPath() == "" {
		return nil, fmt.Errorf("path is required")
	}

	var pluginOptions options.Options
	if len(req.GetRawOptions()) > 0 {
		if err := json.Unmarshal(req.GetRawOptions(), &pluginOptions); err != nil {
			return nil, fmt.Errorf("unmarshal raw_options: %w", err)
		}
	}

	// A directory claim hands Parse the project directory; parse every
	// rendered manifest file directly inside it. A file path (e.g. from a
	// config-file project entry) is parsed as-is.
	var paths []string
	if info, err := os.Stat(req.GetPath()); err != nil {
		return nil, fmt.Errorf("stat path: %w", err)
	} else if info.IsDir() {
		files, err := manifestFiles(req.GetPath())
		if err != nil {
			return nil, fmt.Errorf("read project directory: %w", err)
		}
		for _, f := range files {
			paths = append(paths, filepath.Join(req.GetPath(), f))
		}
	} else {
		paths = []string{req.GetPath()}
	}

	resp := &pluginpb.ParseResponse{Tree: &tree.Tree{Providers: map[string]*tree.Provider{}}}
	seenIDs := map[string]int{}
	unknownGVKs := map[string]bool{}
	skipped := map[string]int{}

	for _, path := range paths {
		docs, docErrs, err := manifest.Load(path)
		if err != nil {
			return nil, fmt.Errorf("read manifest: %w", err)
		}
		for _, e := range docErrs {
			resp.Diagnostics = append(resp.Diagnostics, &parserpb.Diagnostic{
				Error:   fmt.Sprintf("%s: %s", path, e),
				Type:    parserpb.DiagnosticType_DIAGNOSTIC_TYPE_PARSE_ERROR,
				Warning: true,
			})
		}

		for _, d := range docs {
			switch manifest.Classify(d) {
			case manifest.ClassManaged:
				info, _ := mappings.Lookup(d.Group, d.Kind)
				res := convert.Resource(d, info, path, pluginOptions.DefaultRegion)
				if n := seenIDs[res.Id]; n > 0 {
					res.Id = fmt.Sprintf("%s#%d", res.Id, n)
				}
				seenIDs[res.Id]++
				addResource(resp.Tree, info, res)

			case manifest.ClassUnknownManaged:
				gvk := d.Group + "/" + d.Kind
				resp.Tree.UnsupportedResources = append(resp.Tree.UnsupportedResources, &tree.Resource{
					Id:          fmt.Sprintf("%s/%s", gvk, resourceFallbackName(d)),
					Type:        gvk,
					IsSupported: false,
				})
				unknownGVKs[gvk] = true

			case manifest.ClassCrossplane:
				skipped["crossplane"]++

			default:
				skipped["other"]++
			}
		}
	}

	for _, gvk := range sortedStringKeys(unknownGVKs) {
		resp.Diagnostics = append(resp.Diagnostics, &parserpb.Diagnostic{
			Error:   fmt.Sprintf("unknown managed resource GVK %s — not in the plugin's mapping tables; regenerate mappings against a newer provider version", gvk),
			Type:    parserpb.DiagnosticType_DIAGNOSTIC_TYPE_PARSE_ERROR,
			Warning: true,
		})
	}
	if skipped["crossplane"] > 0 || skipped["other"] > 0 {
		resp.Diagnostics = append(resp.Diagnostics, &parserpb.Diagnostic{
			Error:   fmt.Sprintf("skipped %d non-priceable document(s): %d crossplane machinery, %d other", skipped["crossplane"]+skipped["other"], skipped["crossplane"], skipped["other"]),
			Type:    parserpb.DiagnosticType_DIAGNOSTIC_TYPE_PARSE_ERROR,
			Ignored: true,
		})
	}

	return resp, nil
}

func addResource(t *tree.Tree, info mappings.Info, res *tree.Resource) {
	provider, ok := t.Providers[info.ProviderKey]
	if !ok {
		provider = &tree.Provider{Services: map[string]*tree.Service{}}
		t.Providers[info.ProviderKey] = provider
	}
	service, ok := provider.Services[info.Service]
	if !ok {
		service = &tree.Service{}
		provider.Services[info.Service] = service
	}
	service.Resources = append(service.Resources, res)
}

func resourceFallbackName(d manifest.Doc) string {
	if n := d.Annotation("crossplane.io/composition-resource-name"); n != "" {
		return n
	}
	if n := d.Name(); n != "" {
		return n
	}
	return d.GenerateName()
}

func sortedStringKeys(m map[string]bool) []string {
	keys := make([]string, 0, len(m))
	for k := range m {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	return keys
}
