package main

import (
	"context"
	"fmt"
	"sort"
	"strings"

	"github.com/dingdayu/go-viya"
	"github.com/spf13/cobra"
)

// Context source ranks decide conflicts as a group: a value from a higher
// priority source wins, and a lower-priority ID never overrides an explicit
// --context-name.
const (
	contextSourceDiscovered = 0
	contextSourceProfile    = 10
	contextSourceEnv        = 20
	contextSourceUser       = 30
	contextSourceProject    = 40
	contextSourceCLI        = 50
)

type contextSelection struct {
	ID           string
	Name         string
	IDSource     string
	NameSource   string
	IDExplicit   bool
	NameExplicit bool
}

type resolvedContext struct {
	ID        string `json:"id"`
	Name      string `json:"name,omitempty"`
	Source    string `json:"source,omitempty"`
	MatchedBy string `json:"matchedBy,omitempty"`
}

func contextSourceRank(source string) int {
	switch source {
	case "cli", "flag":
		return contextSourceCLI
	case "plan", "project":
		return contextSourceProject
	case "user":
		return contextSourceUser
	case "env":
		return contextSourceEnv
	case "profile":
		return contextSourceProfile
	default:
		return contextSourceDiscovered
	}
}

// resolveComputeContext resolves a Compute context as one unit. It rejects
// ambiguous names, verifies an ID/name pair when both are explicit, and never
// picks the first context returned by the server.
func resolveComputeContext(ctx context.Context, client *viya.Client, sel contextSelection) (resolvedContext, error) {
	id := strings.TrimSpace(sel.ID)
	name := strings.TrimSpace(sel.Name)
	idRank := contextSourceRank(sel.IDSource)
	nameRank := contextSourceRank(sel.NameSource)

	if id != "" && name != "" && !sel.NameExplicit && idRank > nameRank {
		// A lower-priority configured name must not override an explicit ID.
		name = ""
	}
	if id != "" && name != "" && sel.NameExplicit && nameRank >= idRank {
		// An explicit --context-name wins over a lower-priority configured ID.
		if idRank < nameRank {
			id = ""
		}
	}

	switch {
	case id != "" && name != "":
		return verifyContextPair(ctx, client, id, name, sel)
	case name != "":
		return resolveContextByName(ctx, client, name, sel.NameSource)
	case id != "":
		return resolveContextByID(ctx, client, id, sel.IDSource)
	default:
		return resolveUniqueContext(ctx, client)
	}
}

func verifyContextPair(ctx context.Context, client *viya.Client, id string, name string, sel contextSelection) (resolvedContext, error) {
	if client == nil {
		return resolvedContext{ID: id, Name: name, Source: pickContextSource(sel.IDSource, sel.NameSource), MatchedBy: "pair"}, nil
	}
	info, err := client.GetComputeContextInfo(ctx, id)
	if err != nil {
		return resolvedContext{ID: id, Name: name, Source: pickContextSource(sel.IDSource, sel.NameSource)}, fmt.Errorf("verify compute context %q: %w", id, err)
	}
	if info.Name != "" && info.Name != name {
		return resolvedContext{ID: id, Name: info.Name, Source: pickContextSource(sel.IDSource, sel.NameSource)}, fmt.Errorf("compute context ID %q is named %q, not %q; pass one consistent --context-id/--context-name pair", id, info.Name, name)
	}
	return resolvedContext{ID: id, Name: name, Source: pickContextSource(sel.IDSource, sel.NameSource), MatchedBy: "pair"}, nil
}

func resolveContextByID(ctx context.Context, client *viya.Client, id, source string) (resolvedContext, error) {
	if client == nil {
		return resolvedContext{ID: id, Source: source, MatchedBy: "id"}, nil
	}
	info, err := client.GetComputeContextInfo(ctx, id)
	if err != nil {
		if viya.IsNotFound(err) {
			return resolvedContext{ID: id, Source: source}, fmt.Errorf("compute context ID %q was not found or is not visible to this identity", id)
		}
		return resolvedContext{ID: id, Source: source}, fmt.Errorf("get compute context %q: %w", id, err)
	}
	return resolvedContext{ID: info.ID, Name: info.Name, Source: source, MatchedBy: "id"}, nil
}

func resolveContextByName(ctx context.Context, client *viya.Client, name, source string) (resolvedContext, error) {
	if client == nil {
		return resolvedContext{Name: name, Source: source, MatchedBy: "name"}, nil
	}
	contexts, err := listAllComputeContexts(ctx, client)
	if err != nil {
		return resolvedContext{}, err
	}
	var matches []viya.ComputeContext
	for _, item := range contexts {
		if item.Name == name {
			matches = append(matches, item)
		}
	}
	switch len(matches) {
	case 1:
		return resolvedContext{ID: matches[0].ID, Name: matches[0].Name, Source: source, MatchedBy: "name"}, nil
	case 0:
		for _, item := range contexts {
			if item.ID == name {
				return resolvedContext{Name: name, Source: source}, fmt.Errorf("%q is a compute context ID, not a context name; pass --context-id %s", name, name)
			}
		}
		return resolvedContext{Name: name, Source: source}, fmt.Errorf("compute context named %q was not found; visible contexts: %s", name, describeContexts(contexts))
	default:
		return resolvedContext{Name: name, Source: source}, fmt.Errorf("compute context name %q is ambiguous; choose one with --context-id: %s", name, describeContexts(matches))
	}
}

func resolveUniqueContext(ctx context.Context, client *viya.Client) (resolvedContext, error) {
	contexts, err := listAllComputeContexts(ctx, client)
	if err != nil {
		return resolvedContext{}, err
	}
	switch len(contexts) {
	case 0:
		return resolvedContext{}, fmt.Errorf("no compute contexts are visible to this identity; check permissions or pass --context-id/--context-name")
	case 1:
		return resolvedContext{ID: contexts[0].ID, Name: contexts[0].Name, Source: "discovered", MatchedBy: "unique"}, nil
	default:
		return resolvedContext{}, fmt.Errorf("multiple compute contexts are visible; choose one with --context-name or --context-id: %s", describeContexts(contexts))
	}
}

func listAllComputeContexts(ctx context.Context, client *viya.Client) ([]viya.ComputeContext, error) {
	var contexts []viya.ComputeContext
	for item, err := range viya.ListAll[viya.ComputeContext](ctx, client, "/compute/contexts", viya.ListOptions{Limit: 100}) {
		if err != nil {
			return nil, fmt.Errorf("list compute contexts: %w", err)
		}
		contexts = append(contexts, item)
	}
	return contexts, nil
}

func describeContexts(contexts []viya.ComputeContext) string {
	if len(contexts) == 0 {
		return "(none)"
	}
	parts := make([]string, 0, len(contexts))
	for i, item := range contexts {
		if i >= 20 {
			parts = append(parts, fmt.Sprintf("... and %d more", len(contexts)-20))
			break
		}
		if item.Name != "" {
			parts = append(parts, fmt.Sprintf("%s (%s)", item.Name, item.ID))
			continue
		}
		parts = append(parts, item.ID)
	}
	sort.Strings(parts)
	return strings.Join(parts, ", ")
}

func pickContextSource(primary, secondary string) string {
	if contextSourceRank(primary) >= contextSourceRank(secondary) {
		if primary == "" {
			return secondary
		}
		return primary
	}
	return secondary
}

// adoptComputeSession verifies a caller-provided session and reports the
// context it is actually running in. The CLI never deletes an adopted session.
//
// The Compute session representation does not document a contextId member. When
// the deployment exposes a context link, it is used and checked; otherwise the
// context is reported as unverified rather than guessed.
func adoptComputeSession(ctx context.Context, client *viya.Client, sessionID string, selected resolvedContext) (viya.ComputeSession, resolvedContext, error) {
	session, err := client.GetComputeSessionInfo(ctx, sessionID)
	if err != nil {
		if viya.IsNotFound(err) {
			return session, selected, fmt.Errorf("compute session %q was not found or has ended; omit --session-id to create a new session", sessionID)
		}
		return session, selected, fmt.Errorf("get compute session %q: %w", sessionID, err)
	}
	actual := selected
	actual.Source = "session-unverified"
	actual.MatchedBy = "session"
	if contextID := computeSessionContextID(session); contextID != "" {
		actual.ID = contextID
		actual.Source = "session"
		if actual.Name == "" {
			if info, err := client.GetComputeContextInfo(ctx, contextID); err == nil {
				actual.Name = info.Name
			}
		}
		if selected.ID != "" && selected.ID != contextID {
			return session, actual, fmt.Errorf("compute session %q runs in context %q, but this invocation selected context %q; omit --context-id/--context-name or choose a session in the selected context", sessionID, contextID, selected.ID)
		}
		return session, actual, nil
	}
	if selected.ID == "" {
		// The API did not expose the session context. Continue, but make it
		// explicit that the context is unverified rather than claiming a match.
		return session, actual, nil
	}
	return session, actual, nil
}

// computeSessionContextID extracts a context ID from session links when the
// deployment provides one. This is best-effort and never invented.
func computeSessionContextID(session viya.ComputeSession) string {
	for _, link := range session.Links {
		href := firstNonEmpty(link.Href, link.URI)
		if href == "" {
			continue
		}
		marker := "/compute/contexts/"
		index := strings.Index(href, marker)
		if index < 0 {
			continue
		}
		rest := href[index+len(marker):]
		if end := strings.IndexAny(rest, "/?#"); end >= 0 {
			rest = rest[:end]
		}
		if rest != "" {
			return rest
		}
	}
	return ""
}

func newComputeCommand(ioStreams cliIO) *cobra.Command {
	opts := &computeOptions{cfg: cliConfig{}}
	cmd := &cobra.Command{
		Use:   "compute",
		Short: "Discover Compute contexts",
		RunE: func(cmd *cobra.Command, args []string) error {
			if len(args) > 0 {
				return usageError{err: fmt.Errorf("unknown compute command %q; use `viya-cli workflow check|run` for multi-step SAS workflows", strings.Join(args, " "))}
			}
			return cmd.Help()
		},
	}
	addConfigFlags(cmd.PersistentFlags(), &opts.cfg)
	cmd.AddCommand(newComputeContextsCommand(ioStreams, opts))
	return cmd
}

type computeOptions struct {
	cfg cliConfig
}

func newComputeContextsCommand(ioStreams cliIO, opts *computeOptions) *cobra.Command {
	var limit int
	var filterName string
	cmd := &cobra.Command{
		Use:   "contexts",
		Short: "List visible Compute contexts without creating a session",
		RunE: func(cmd *cobra.Command, args []string) error {
			cfg := configFromCommand(cmd, opts.cfg)
			return runViyaCommandContext(cmd.Context(), ioStreams, cfg, func(ctx context.Context, client *viya.Client) (any, error) {
				contexts, err := listAllComputeContexts(ctx, client)
				if err != nil {
					return nil, err
				}
				filterName = strings.ToLower(strings.TrimSpace(filterName))
				items := make([]viya.ComputeContext, 0, len(contexts))
				for _, item := range contexts {
					if filterName != "" && !strings.Contains(strings.ToLower(item.Name), filterName) {
						continue
					}
					items = append(items, item)
					if limit > 0 && len(items) >= limit {
						break
					}
				}
				return viya.ComputeContextsResponse{Count: len(items), Items: items}, nil
			})
		},
	}
	cmd.Flags().IntVar(&limit, "limit", 50, "Maximum contexts to return")
	cmd.Flags().StringVar(&filterName, "filter-name", "", "Case-insensitive context name substring filter")
	return cmd
}
