// Command boxplane-docker-adapter is a small diagnostic entry point for the
// Docker Sandboxes adapter. It intentionally exposes no arbitrary API proxy.
package main

import (
	"context"
	"encoding/json"
	"fmt"
	"os"

	"github.com/newnol/boxplane/internal/dockercloud"
)

func main() {
	if len(os.Args) != 2 || (os.Args[1] != "capabilities" && os.Args[1] != "list") {
		fmt.Fprintln(os.Stderr, "usage: boxplane-docker-adapter {capabilities|list}")
		os.Exit(2)
	}
	adapter, err := dockercloud.New(dockercloud.Config{
		BaseURL:     os.Getenv("DOCKER_CLOUD_API_URL"),
		AccessToken: os.Getenv("DOCKER_SANDBOXES_ACCESS_TOKEN"),
	})
	if err != nil {
		fail(err)
	}
	ctx := context.Background()
	switch os.Args[1] {
	case "capabilities":
		v, err := adapter.Capabilities(ctx)
		if err != nil {
			fail(err)
		}
		printJSON(v)
	case "list":
		var all []any
		cursor := ""
		for {
			page, err := adapter.ListInventory(ctx, cursor)
			if err != nil {
				fail(err)
			}
			for _, item := range page.Items {
				all = append(all, item)
			}
			if page.Next == "" {
				break
			}
			if string(page.Next) == cursor {
				fail(fmt.Errorf("Docker Sandboxes API repeated page token"))
			}
			cursor = string(page.Next)
		}
		printJSON(all)
	}
}

func printJSON(v any) {
	if err := json.NewEncoder(os.Stdout).Encode(v); err != nil {
		fail(err)
	}
}
func fail(err error) { fmt.Fprintln(os.Stderr, err); os.Exit(1) }
