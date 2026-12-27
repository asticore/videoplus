package httpx

import (
	"encoding/json"
	"reflect"
	"regexp"
	"strings"
)

var pathParam = regexp.MustCompile(`\{(\w+)(\.\.\.)?\}`)

// OpenAPI describes routes as an OpenAPI 3.1 document.
func OpenAPI(version string, routes []Route) map[string]any {
	schemas := map[string]any{}
	paths := map[string]any{}
	for _, rt := range routes {
		op := map[string]any{
			"summary":   rt.Summary,
			"responses": map[string]any{"default": response(rt.Resp, schemas)},
			"x-access":  [...]string{"public", "user", "admin"}[rt.Access],
		}
		if rt.Module != "" {
			op["tags"] = []string{rt.Module}
		}
		if rt.Access == Public {
			op["security"] = []any{}
		}
		if rt.Req != nil {
			op["requestBody"] = map[string]any{"required": true, "content": map[string]any{
				"application/json": map[string]any{"schema": schema(reflect.TypeOf(rt.Req), schemas)}}}
		}
		var params []any
		for _, m := range pathParam.FindAllStringSubmatch(rt.Path, -1) {
			params = append(params, map[string]any{"name": m[1], "in": "path", "required": true, "schema": map[string]any{"type": "string"}})
		}
		if params != nil {
			op["parameters"] = params
		}
		p := pathParam.ReplaceAllString(rt.Path, "{$1}")
		if paths[p] == nil {
			paths[p] = map[string]any{}
		}
		paths[p].(map[string]any)[strings.ToLower(rt.Method)] = op
	}
	return map[string]any{
		"openapi":  "3.1.0",
		"info":     map[string]any{"title": "Video Plus API", "version": version},
		"paths":    paths,
		"security": []any{map[string]any{"token": []string{}}},
		"components": map[string]any{
			"schemas": schemas,
			"securitySchemes": map[string]any{"token": map[string]any{
				"type": "http", "scheme": "bearer", "description": "An API key or a token from POST /api/auth/login."}},
		},
	}
}

func response(v any, schemas map[string]any) map[string]any {
	out := map[string]any{"description": "Success"}
	if v != nil {
		out["content"] = map[string]any{"application/json": map[string]any{"schema": schema(reflect.TypeOf(v), schemas)}}
	}
	return out
}

func schema(t reflect.Type, schemas map[string]any) map[string]any {
	if t == reflect.TypeFor[json.RawMessage]() {
		return map[string]any{}
	}
	switch t.Kind() {
	case reflect.Pointer:
		return map[string]any{"anyOf": []any{schema(t.Elem(), schemas), map[string]any{"type": "null"}}}
	case reflect.Slice, reflect.Array:
		return map[string]any{"type": "array", "items": schema(t.Elem(), schemas)}
	case reflect.Map:
		return map[string]any{"type": "object", "additionalProperties": schema(t.Elem(), schemas)}
	case reflect.String:
		return map[string]any{"type": "string"}
	case reflect.Bool:
		return map[string]any{"type": "boolean"}
	case reflect.Float32, reflect.Float64:
		return map[string]any{"type": "number"}
	case reflect.Int, reflect.Int8, reflect.Int16, reflect.Int32, reflect.Int64, reflect.Uint, reflect.Uint32, reflect.Uint64:
		return map[string]any{"type": "integer"}
	case reflect.Struct:
		if t.Name() == "" {
			return object(t, schemas)
		}
		name := t.Name()
		if i := strings.LastIndex(t.PkgPath(), "/"); i >= 0 {
			name = t.PkgPath()[i+1:] + "." + name
		}
		if _, ok := schemas[name]; !ok {
			schemas[name] = nil // stops recursion on self-referencing types
			schemas[name] = object(t, schemas)
		}
		return map[string]any{"$ref": "#/components/schemas/" + name}
	default:
		return map[string]any{}
	}
}

func object(t reflect.Type, schemas map[string]any) map[string]any {
	props := map[string]any{}
	var walk func(reflect.Type)
	walk = func(t reflect.Type) {
		for i := range t.NumField() {
			f := t.Field(i)
			name, _, _ := strings.Cut(f.Tag.Get("json"), ",")
			if f.Anonymous && name == "" && f.Type.Kind() == reflect.Struct {
				walk(f.Type)
				continue
			}
			if name == "-" || !f.IsExported() {
				continue
			}
			if name == "" {
				name = f.Name
			}
			props[name] = schema(f.Type, schemas)
		}
	}
	walk(t)
	return map[string]any{"type": "object", "properties": props}
}
