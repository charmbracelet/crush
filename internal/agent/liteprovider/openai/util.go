//go:build liteprovider

package openai

import "github.com/google/uuid"

func sourceID(_, _ string) string {
	return uuid.NewString()
}

func jsonSchemaResponseFormat(name, description string, schemaMap map[string]any) map[string]any {
	jsonSchema := map[string]any{
		"name":   name,
		"schema": schemaMap,
		"strict": true,
	}
	if description != "" {
		jsonSchema["description"] = description
	}
	return map[string]any{
		"type":        "json_schema",
		"json_schema": jsonSchema,
	}
}

// addAdditionalPropertiesFalse recursively adds "additionalProperties": false
// to all object schemas. This is required by OpenAI's strict mode for
// structured outputs.
func addAdditionalPropertiesFalse(schema map[string]any) {
	if schema["type"] == "object" {
		if _, hasAdditional := schema["additionalProperties"]; !hasAdditional {
			schema["additionalProperties"] = false
		}
		if properties, ok := schema["properties"].(map[string]any); ok {
			for _, propValue := range properties {
				if propSchema, ok := propValue.(map[string]any); ok {
					addAdditionalPropertiesFalse(propSchema)
				}
			}
		}
	}
	if items, ok := schema["items"].(map[string]any); ok {
		addAdditionalPropertiesFalse(items)
	}
}
