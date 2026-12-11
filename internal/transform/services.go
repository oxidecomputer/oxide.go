package transform

import (
	"fmt"
	"go/token"
	"slices"
	"strings"

	"github.com/oxidecomputer/oxide.go/internal/config"
	"github.com/oxidecomputer/oxide.go/internal/ir"
)

// buildServices groups operations into a hierarchical service tree (e.g. System -> Networking)
// based on slash-delimited OpenAPI tags and applies prefix-stripping rules from cfg.
func buildServices(spec *ir.Spec, cfg *config.Config, namer *Namer) error {
	rootMap := make(map[string]*ir.Service)

	getOrCreate := func(tag string) *ir.Service {
		segments := strings.Split(tag, "/")
		var current *ir.Service
		pathSoFar := ""
		for i, seg := range segments {
			if i > 0 {
				pathSoFar += "/"
			}
			pathSoFar += seg
			if i == 0 {
				svc, ok := rootMap[seg]
				if !ok {
					fieldName := namer.Exported(seg)
					svc = &ir.Service{
						Segment:    seg,
						FieldName:  fieldName,
						GoTypeName: fieldName + "Service",
						FileName:   "service_" + sanitizeFileSegment(seg) + "_gen.go",
					}
					rootMap[seg] = svc
				}
				current = svc
			} else {
				var child *ir.Service
				for _, sub := range current.Subservices {
					if sub.Segment == seg {
						child = sub
						break
					}
				}
				if child == nil {
					fieldName := namer.Exported(seg)
					prefixName := strings.TrimSuffix(current.GoTypeName, "Service")
					fileKey := sanitizeFileSegment(strings.ReplaceAll(pathSoFar, "/", "_"))
					child = &ir.Service{
						Segment:    seg,
						FieldName:  fieldName,
						GoTypeName: prefixName + fieldName + "Service",
						FileName:   "service_" + fileKey + "_gen.go",
					}
					current.Subservices = append(current.Subservices, child)
				}
				current = child
			}
		}
		current.Tag = tag
		if rule, ok := cfg.Services[tag]; ok && rule.Name != "" {
			current.FieldName = rule.Name
		}
		return current
	}

	for _, op := range spec.Operations {
		svc := getOrCreate(op.Tag)
		methodRaw := op.OperationID
		if rule, ok := cfg.Services[op.Tag]; ok {
			for _, prefix := range rule.StripPrefixes {
				if strings.HasPrefix(methodRaw, prefix) && len(methodRaw) > len(prefix) {
					methodRaw = strings.TrimPrefix(methodRaw, prefix)
					break
				}
			}
		}
		op.GoMethodName = namer.Exported(methodRaw)
		op.ParamsTypeName = namer.Exported(op.OperationID) + "Params"

		var nonPathCount int
		pathByRaw := make(map[string]*ir.Param)
		for _, p := range op.Params {
			p.GoName = namer.Exported(p.RawName)
			if p.Location == ir.ParamPath {
				pathByRaw[p.RawName] = p
			} else {
				nonPathCount++
			}
		}

		// Order positional path parameters by their appearance in the URL template
		// rather than OpenAPI's alphabetical parameter ordering.
		op.PathParams = orderPathParams(op.Path, pathByRaw)
		assignPathArgNames(op.PathParams, namer, cfg)

		op.HasParams = nonPathCount > 0 || op.Body.Kind != ir.BodyNone || !cfg.OmitEmptyParams

		svc.Operations = append(svc.Operations, op)
	}

	// Sort services, subservices, and operations deterministically.
	roots := make([]*ir.Service, 0, len(rootMap))
	for _, svc := range rootMap {
		sortServiceTree(svc)
		roots = append(roots, svc)
	}
	slices.SortFunc(roots, func(a, b *ir.Service) int {
		return strings.Compare(a.FieldName, b.FieldName)
	})
	spec.Services = roots

	// Verify no method name collisions inside any service.
	for _, svc := range roots {
		if err := validateServiceMethods(svc); err != nil {
			return err
		}
	}
	return nil
}

func sortServiceTree(svc *ir.Service) {
	slices.SortFunc(svc.Subservices, func(a, b *ir.Service) int {
		return strings.Compare(a.FieldName, b.FieldName)
	})
	slices.SortFunc(svc.Operations, func(a, b *ir.Operation) int {
		return strings.Compare(a.GoMethodName, b.GoMethodName)
	})
	for _, sub := range svc.Subservices {
		sortServiceTree(sub)
	}
}

func validateServiceMethods(svc *ir.Service) error {
	seen := make(map[string]string, len(svc.Operations)*2)
	for _, op := range svc.Operations {
		if prev, dup := seen[op.GoMethodName]; dup {
			return fmt.Errorf("service %q: method name collision %q between %q and %q",
				svc.GoTypeName, op.GoMethodName, prev, op.OperationID)
		}
		seen[op.GoMethodName] = op.OperationID
		if op.Paginated {
			allName := op.GoMethodName + "All"
			if prev, dup := seen[allName]; dup {
				return fmt.Errorf("service %q: iterator method collision %q between %q and %q",
					svc.GoTypeName, allName, prev, op.OperationID)
			}
			seen[allName] = op.OperationID + " (iterator)"
		}
		if op.Response.Kind == ir.ResponseWebSocket {
			reqName := op.GoMethodName + "Request"
			if prev, dup := seen[reqName]; dup {
				return fmt.Errorf("service %q: websocket request method collision %q between %q and %q",
					svc.GoTypeName, reqName, prev, op.OperationID)
			}
			seen[reqName] = op.OperationID + " (request)"
		}
	}
	for _, sub := range svc.Subservices {
		if err := validateServiceMethods(sub); err != nil {
			return err
		}
	}
	return nil
}

func sanitizeFileSegment(s string) string {
	return strings.ReplaceAll(strings.ToLower(s), "-", "_")
}

// orderPathParams extracts path parameters in the exact left-to-right order in
// which their {name} placeholders appear in pathTemplate.
func orderPathParams(pathTemplate string, byRaw map[string]*ir.Param) []*ir.Param {
	if len(byRaw) == 0 {
		return nil
	}
	ordered := make([]*ir.Param, 0, len(byRaw))
	seen := make(map[string]bool, len(byRaw))
	rest := pathTemplate
	for {
		open := strings.IndexByte(rest, '{')
		if open == -1 {
			break
		}
		closeIdx := strings.IndexByte(rest[open:], '}')
		if closeIdx == -1 {
			break
		}
		name := rest[open+1 : open+closeIdx]
		if p, ok := byRaw[name]; ok && !seen[name] {
			ordered = append(ordered, p)
			seen[name] = true
		}
		rest = rest[open+closeIdx+1:]
	}
	// Append any path params not matched in the template deterministically.
	if len(ordered) < len(byRaw) {
		var leftovers []string
		for k := range byRaw {
			if !seen[k] {
				leftovers = append(leftovers, k)
			}
		}
		slices.Sort(leftovers)
		for _, k := range leftovers {
			ordered = append(ordered, byRaw[k])
		}
	}
	return ordered
}

// assignPathArgNames populates safe Go parameter identifiers for positional
// path arguments, avoiding Go keywords, generated local variables, and imported
// package names.
func assignPathArgNames(params []*ir.Param, namer *Namer, cfg *config.Config) {
	used := map[string]bool{
		"s":          true,
		"ctx":        true,
		"params":     true,
		"dial":       true,
		"reqPath":    true,
		"query":      true,
		"headers":    true,
		"formValues": true,
		"out":        true,
		"req":        true,
		"err":        true,
		"zero":       true,
		"p":          true,
		"pageToken":  true,
		"context":    true,
		"http":       true,
		"url":        true,
		"strconv":    true,
		"time":       true,
		"fmt":        true,
		"io":         true,
		"iter":       true,
		"uuid":       true,
		"netip":      true,
		"jsontext":   true,
	}
	if cfg.HasSeparateTypesPackage() {
		used[cfg.TypesPackage] = true
	}
	for _, p := range params {
		name := namer.Unexported(p.GoName)
		if token.IsKeyword(name) || used[name] {
			name += "Param"
		}
		for used[name] {
			name += "Param"
		}
		used[name] = true
		p.ArgName = name
	}
}
