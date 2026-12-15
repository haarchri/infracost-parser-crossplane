package server

import (
	"bufio"
	"context"
	"io"
	"os"
	"path/filepath"
	"strings"

	pluginpb "github.com/infracost/proto/gen/go/infracost/plugin"

	"github.com/upbound/infracost-parser-crossplane/internal/mappings"
)

// sniffLimit caps how much of a file the identification scan reads. Rendered
// manifests put an apiVersion near the top of every document, so a managed
// resource almost always appears within this window even in large files.
const sniffLimit = 4 * 1024 * 1024

func (s *Server) IdentifyProjects(_ context.Context, req *pluginpb.IdentifyProjectsRequest) (*pluginpb.IdentifyProjectsResponse, error) {
	files, err := manifestFiles(req.GetDirectory())
	if err != nil {
		// Return an empty response rather than an error for paths we can't read.
		return &pluginpb.IdentifyProjectsResponse{}, nil
	}

	trace("IdentifyProjects dir=%s claimed=%v", req.GetDirectory(), files)
	if len(files) == 0 {
		return &pluginpb.IdentifyProjectsResponse{}, nil
	}
	// Claim the whole directory as one project. The official kubernetes
	// parser also directory-claims YAML dirs, and the CLI resolves competing
	// directory claims by identification priority — a file-level claim loses
	// to its directory claim regardless of priority, so file claims are not
	// an option here.
	return &pluginpb.IdentifyProjectsResponse{Directory: true}, nil
}

// manifestFiles returns the YAML files directly inside dir that contain at
// least one Upjet managed-resource document.
func manifestFiles(dir string) ([]string, error) {
	entries, err := os.ReadDir(dir)
	if err != nil {
		return nil, err
	}
	var files []string
	for _, entry := range entries {
		if entry.IsDir() {
			continue
		}
		ext := strings.ToLower(filepath.Ext(entry.Name()))
		if ext != ".yaml" && ext != ".yml" {
			continue
		}
		if containsManagedResource(filepath.Join(dir, entry.Name())) {
			files = append(files, entry.Name())
		}
	}
	return files, nil
}

// containsManagedResource line-scans a YAML file for an apiVersion whose group
// carries an Upjet managed-resource suffix (e.g. ec2.aws.m.upbound.io/v1beta1).
// Cheap by design: identification runs for every directory of a repo.
func containsManagedResource(path string) bool {
	f, err := os.Open(path)
	if err != nil {
		return false
	}
	defer f.Close()

	scanner := bufio.NewScanner(io.LimitReader(f, sniffLimit))
	scanner.Buffer(make([]byte, 64*1024), 1024*1024)
	for scanner.Scan() {
		line := strings.TrimSpace(scanner.Text())
		value, ok := strings.CutPrefix(line, "apiVersion:")
		if !ok {
			continue
		}
		group, _, ok := strings.Cut(strings.TrimSpace(value), "/")
		if !ok {
			continue
		}
		if mappings.IsManagedResourceGroup(group) {
			return true
		}
	}
	return false
}
