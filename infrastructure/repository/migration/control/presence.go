package control

import (
	"encoding/json"
	"fmt"
	"reflect"
	"strings"
	"time"
)

// requireJSONFields distinguishes a missing required key from a present zero
// value. Every exported JSON field without omitempty is normative-required;
// every present known field must be non-null. Typed validation still owns the
// value rules after this structural pass.
func requireJSONFields(raw []byte, dst any) error {
	var document any
	if err := json.Unmarshal(raw, &document); err != nil {
		return err
	}
	return checkJSONValue(reflect.ValueOf(dst).Elem(), document, "$")
}

func checkJSONValue(target reflect.Value, value any, path string) error {
	if value == nil {
		return fmt.Errorf("%s must not be null", path)
	}
	if target.Type() == reflect.TypeFor[time.Time]() {
		return nil
	}
	switch target.Kind() {
	case reflect.Struct:
		object, ok := value.(map[string]any)
		if !ok {
			return fmt.Errorf("%s must be an object", path)
		}
		typ := target.Type()
		for i := 0; i < target.NumField(); i++ {
			field := typ.Field(i)
			if field.PkgPath != "" {
				continue
			}
			tag := field.Tag.Get("json")
			name, options, _ := strings.Cut(tag, ",")
			if name == "-" {
				continue
			}
			if name == "" {
				name = field.Name
			}
			fieldPath := path + "." + name
			fieldValue, exists := object[name]
			if !exists {
				if strings.Contains(options, "omitempty") {
					continue
				}
				return fmt.Errorf("%s is required", fieldPath)
			}
			if err := checkJSONValue(target.Field(i), fieldValue, fieldPath); err != nil {
				return err
			}
		}
		return nil
	case reflect.Slice, reflect.Array:
		items, ok := value.([]any)
		if !ok {
			return fmt.Errorf("%s must be an array", path)
		}
		for i, item := range items {
			if err := checkJSONValue(reflect.New(target.Type().Elem()).Elem(), item, fmt.Sprintf("%s[%d]", path, i)); err != nil {
				return err
			}
		}
		return nil
	case reflect.Map:
		object, ok := value.(map[string]any)
		if !ok {
			return fmt.Errorf("%s must be an object", path)
		}
		for key, item := range object {
			if err := checkJSONValue(reflect.New(target.Type().Elem()).Elem(), item, path+"."+key); err != nil {
				return err
			}
		}
		return nil
	case reflect.Pointer:
		return checkJSONValue(reflect.New(target.Type().Elem()).Elem(), value, path)
	case reflect.Interface:
		return nil
	default:
		return nil
	}
}
