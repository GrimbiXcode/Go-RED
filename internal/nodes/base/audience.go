package base

import (
	"github.com/GrimbiXcode/Go-RED/internal/registry"
	"github.com/GrimbiXcode/Go-RED/internal/typedvalue"
)

// ResolveText resolves v to a text; what does not exist is empty.
func ResolveText(v typedvalue.Value, r typedvalue.Resolver) (string, error) {
	value, err := v.Resolve(r)
	if err != nil || value == nil {
		return "", err
	}
	return ToString(value), nil
}

// DashboardProperty is the setting for which dashboard shows something.
func DashboardProperty(order int) registry.Property {
	return registry.Property{
		Type: "string", Label: "Dashboard", Order: order, Widget: registry.WidgetDashboard, Default: "",
	}
}

// AudienceUser reads the setting of AudienceUserProperty.
func AudienceUser(config map[string]any) typedvalue.Value {
	if raw, ok := config["user"]; ok {
		return ParseValue(raw)
	}
	return typedvalue.Value{Type: typedvalue.TypeString}
}

// AudienceUserProperty is the setting for which user sees something.
func AudienceUserProperty(order int) registry.Property {
	return registry.Property{
		Type: "object", Label: "User or device", Order: order, Widget: registry.WidgetTypedInput,
		Placeholder: "everybody",
		Default:     map[string]any{"type": "str", "value": ""},
		TypedInput:  &registry.TypedInputOptions{Types: registry.ValueTypes, Default: "str"},
	}
}
