package agents

import (
	"context"
	"fmt"
	"strings"

	"github.com/vishnuprasad2004/argus/internal/types"
	"google.golang.org/genai"
)

// ToolRequest carries request-scoped inputs that are safe for a registered tool.
type ToolRequest struct {
	Query string
	Logs  []types.LogEntry
}

type ToolHandler func(context.Context, ToolRequest, map[string]any) (string, error)

type ToolDefinition struct {
	Name        string
	Description string
	Parameters  *genai.Schema
	Validate    func(map[string]any) error
	Execute     ToolHandler
}

type ToolRegistry struct {
	definitions map[string]ToolDefinition
	order       []string
}

func NewToolRegistry() *ToolRegistry {
	return &ToolRegistry{definitions: make(map[string]ToolDefinition)}
}

func (r *ToolRegistry) Register(def ToolDefinition) error {
	if r == nil || strings.TrimSpace(def.Name) == "" || def.Execute == nil || def.Validate == nil {
		return fmt.Errorf("tool name, validator, and handler are required")
	}
	if _, exists := r.definitions[def.Name]; exists {
		return fmt.Errorf("tool %q is already registered", def.Name)
	}
	r.definitions[def.Name] = def
	r.order = append(r.order, def.Name)
	return nil
}

func (r *ToolRegistry) declarations() []*genai.Tool {
	declarations := make([]*genai.FunctionDeclaration, 0, len(r.order))
	for _, name := range r.order {
		def := r.definitions[name]
		declarations = append(declarations, &genai.FunctionDeclaration{Name: def.Name, Description: def.Description, Parameters: def.Parameters})
	}
	return []*genai.Tool{{FunctionDeclarations: declarations}}
}

func (r *ToolRegistry) execute(ctx context.Context, name string, request ToolRequest, args map[string]any) (string, error) {
	def, ok := r.definitions[name]
	if !ok {
		return "", fmt.Errorf("unknown tool %q", name)
	}
	if args == nil {
		args = map[string]any{}
	}
	if err := def.Validate(args); err != nil {
		return "", fmt.Errorf("invalid arguments for %s: %w", name, err)
	}
	return def.Execute(ctx, request, args)
}

func stringArgument(args map[string]any, key string, required bool, max int) (string, error) {
	value, exists := args[key]
	if !exists {
		if required {
			return "", fmt.Errorf("%s is required", key)
		}
		return "", nil
	}
	text, ok := value.(string)
	if !ok {
		return "", fmt.Errorf("%s must be a string", key)
	}
	text = strings.TrimSpace(text)
	if required && text == "" {
		return "", fmt.Errorf("%s must not be empty", key)
	}
	if len(text) > max {
		return "", fmt.Errorf("%s exceeds %d characters", key, max)
	}
	return text, nil
}

func exactKeys(args map[string]any, allowed ...string) error {
	for key := range args {
		found := false
		for _, candidate := range allowed {
			if key == candidate {
				found = true
				break
			}
		}
		if !found {
			return fmt.Errorf("unexpected argument %q", key)
		}
	}
	return nil
}
