// Command workflow-mcp serves the workflow HTTP API as Model Context Protocol
// tools over stdio. The API base URL comes from --url, else WORKFLOW_URL.
package main

import (
	"flag"
	"fmt"
	"net/http"
	"os"
	"time"

	"github.com/mark3labs/mcp-go/server"
	"github.com/ssge/workflow/internal/apiclient"
	"github.com/ssge/workflow/internal/mcpserver"
)

func main() {
	baseURL := os.Getenv("WORKFLOW_URL")
	if baseURL == "" {
		baseURL = apiclient.DefaultBaseURL
	}
	flag.StringVar(&baseURL, "url", baseURL, "workflow server base URL (default from WORKFLOW_URL)")
	flag.Parse()
	s := mcpserver.New(baseURL, &http.Client{Timeout: 30 * time.Second})
	if err := server.ServeStdio(s); err != nil {
		fmt.Fprintln(os.Stderr, "workflow-mcp:", err)
		os.Exit(1)
	}
}
