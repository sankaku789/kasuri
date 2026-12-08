package harness

import (
	"context"
	"fmt"
	"net/url"
	"os"
	"path/filepath"
	"time"

	"kasuri/internal/store"
)

func (o *openCodeSession) registerMCP(ctx context.Context, t store.Thread) error {
	exe, err := os.Executable()
	if err != nil {
		return err
	}
	return o.registerMCPWithExecutable(ctx, t, exe)
}
func (o *openCodeSession) registerMCPWithExecutable(ctx context.Context, t store.Thread, exe string) error {
	name := "kasuri-" + t.ID
	query := "?" + url.Values{"location[directory]": []string{t.Cwd}}.Encode()
	path := "/api/experimental/mcp/" + url.PathEscape(name) + query
	// Set the path before sending the request so a lost response still attempts cleanup.
	o.mcpPath = path
	config := Object{"type": "local", "command": []string{exe, "mcp-bridge"}, "cwd": t.Cwd, "codemode": false,
		"environment": Object{"KASURI_HOME": filepath.Dir(t.MCPDir), "KASURI_MCP_TOKEN": t.Token}, "timeout": Object{"execution": 130000}}
	if err := o.server.json(ctx, "PUT", path, Object{"config": config}, nil); err != nil {
		return fmt.Errorf("register Kasuri MCP: %w", err)
	}
	ready, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	poll := time.NewTicker(100 * time.Millisecond)
	defer poll.Stop()
	for {
		var response struct {
			Data []struct {
				Name   string `json:"name"`
				Status struct {
					Status string `json:"status"`
				} `json:"status"`
			} `json:"data"`
		}
		if err := o.server.json(ready, "GET", "/api/mcp"+query, nil, &response); err != nil {
			return fmt.Errorf("check Kasuri MCP registration: %w", err)
		}
		for _, entry := range response.Data {
			if entry.Name != name {
				continue
			}
			switch entry.Status.Status {
			case "connected":
				return nil
			case "failed", "disabled", "needsAuth":
				return fmt.Errorf("Kasuri MCP not connected: %s", entry.Status.Status)
			}
		}
		select {
		case <-ready.Done():
			return fmt.Errorf("Kasuri MCP not ready: %w", ready.Err())
		case <-poll.C:
		}
	}
}
func (o *openCodeSession) unregisterMCP() {
	if o.mcpPath != "" {
		// The actor revokes the credential separately. Failure to unregister therefore
		// leaves no usable registration, and the server exits with the last lease.
		_ = o.server.json(context.WithoutCancel(o.ctx), "DELETE", o.mcpPath, nil, nil)
	}
}
