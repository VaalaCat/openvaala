package main

import (
	"cmp"
	"encoding/json"
	"fmt"
	"maps"
	"reflect"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/VaalaCat/openvaala/pkg/defs"
	"github.com/VaalaCat/openvaala/pkg/runtimeprotocol"
)

// generateSwiftProtocol 遍历线上类型，按顺序写出方法、通知和类型声明。
func generateSwiftProtocol() (string, error) {
	// 1. 从方法、通知和线上帧发现所有可达类型，写出方法表和通知。
	protocol, err := discoverWireProtocol()
	if err != nil {
		return "", err
	}
	var source strings.Builder
	source.WriteString(generatedHeader)
	source.WriteString(swiftProtocolSupport)
	fmt.Fprintf(&source, "public let runtimeProtocolVersion = %s\n\n", swiftString(runtimeprotocol.ProtocolVersion))
	source.WriteString("public enum RuntimeMethods {\n")
	methods := slices.SortedFunc(slices.Values(runtimeprotocol.Methods), func(a, b runtimeprotocol.Method) int {
		return cmp.Compare(a.Name, b.Name)
	})
	for _, method := range methods {
		// 处理函数成功时返回的结构体指针不是可空的 Reply；非指针集合保留其线上 null。
		fmt.Fprintf(&source, "    public static let %s = RPCMethod<%s, %s>(name: %s)\n",
			swiftIdentifier(caseName(method.Name)),
			swiftOptional(protocol.swiftType(method.Params), isWireNullable(method.Params)),
			swiftOptional(protocol.swiftType(method.Result), isWireNullable(method.Result) && method.Result.Kind() != reflect.Pointer),
			swiftString(method.Name))
	}
	source.WriteString("}\n\n")
	protocol.writeSwiftNotifications(&source, "ServerNotification", runtimeprotocol.ServerNotifications)
	protocol.writeSwiftNotifications(&source, "ClientNotification", runtimeprotocol.ClientNotifications)

	// 2. 读取可达字符串类型的 Go 常量，按包和 Swift 名称输出类型。
	enums, err := protocol.getStringEnums()
	if err != nil {
		return "", err
	}
	for _, typ := range slices.SortedFunc(maps.Keys(protocol.types), func(a, b reflect.Type) int {
		return cmp.Or(cmp.Compare(a.PkgPath(), b.PkgPath()), cmp.Compare(swiftIdentifier(protocol.types[a]), swiftIdentifier(protocol.types[b])))
	}) {
		name := swiftIdentifier(protocol.types[typ])
		if typ.Kind() == reflect.Struct {
			fields, err := protocol.getSwiftFields(typ)
			if err != nil {
				return "", err
			}
			switch typ {
			case reflect.TypeFor[defs.Item]():
				writeSwiftUnion(&source, name, "ItemKind", fields, enums[reflect.TypeFor[defs.ItemKind]()])
			case reflect.TypeFor[defs.Content]():
				writeSwiftUnion(&source, name, "ContentKind", fields, enums[reflect.TypeFor[defs.ContentKind]()])
			default:
				writeSwiftStruct(&source, name, "", fields)
			}
		} else if values := enums[typ]; len(values) > 0 {
			writeSwiftStringEnum(&source, name, values)
		} else {
			fmt.Fprintf(&source, "public typealias %s = %s\n\n", name, protocol.swiftUnderlyingType(typ))
		}
	}
	return source.String(), nil
}

// swiftField 是带 Swift 属性名和类型的线上字段。
type swiftField struct {
	name, key, valueType string
	optional, omit       bool
	pointer              bool
}

// getSwiftFields 把结构体的线上字段渲染成 Swift 属性名和类型。
func (p *wireProtocol) getSwiftFields(typ reflect.Type) ([]swiftField, error) {
	fields, err := p.getFields(typ)
	if err != nil {
		return nil, err
	}
	swiftFields := make([]swiftField, len(fields))
	for index, field := range fields {
		swiftFields[index] = swiftField{
			name: swiftIdentifier(field.name), key: field.key, valueType: p.swiftType(field.typ),
			optional: field.optional, omit: field.omit, pointer: field.pointer,
		}
	}
	return swiftFields, nil
}

// swiftType 返回已登记线上类型的 Swift 类型名，可空性由 isWireNullable 决定。
func (p *wireProtocol) swiftType(typ reflect.Type) string {
	switch typ {
	case reflect.TypeFor[json.RawMessage]():
		return "JSONValue"
	case reflect.TypeFor[time.Time]():
		return "String"
	}
	typ = resolveWireType(typ)
	if typ.Kind() == reflect.Pointer {
		return p.swiftType(typ.Elem())
	}
	if name, ok := p.types[typ]; ok {
		return swiftIdentifier(name)
	}
	return p.swiftUnderlyingType(typ)
}

// swiftUnderlyingType 将 Go 标量和容器映射成 Swift 的线上类型。
func (p *wireProtocol) swiftUnderlyingType(typ reflect.Type) string {
	switch typ.Kind() {
	case reflect.Bool:
		return "Bool"
	case reflect.String:
		return "String"
	case reflect.Int, reflect.Int8, reflect.Int16, reflect.Int32, reflect.Int64:
		return upperFirst(typ.Kind().String())
	case reflect.Uint, reflect.Uint8, reflect.Uint16, reflect.Uint32, reflect.Uint64:
		return "UInt" + strings.TrimPrefix(typ.Kind().String(), "uint")
	case reflect.Float32:
		return "Float"
	case reflect.Float64:
		return "Double"
	case reflect.Interface:
		return "JSONValue"
	case reflect.Slice, reflect.Array:
		if typ.Kind() == reflect.Slice && typ.Elem() == reflect.TypeFor[byte]() {
			return "Data"
		}
		return "[" + swiftOptional(p.swiftType(typ.Elem()), isWireNullable(typ.Elem())) + "]"
	case reflect.Map:
		return "[String: " + swiftOptional(p.swiftType(typ.Elem()), isWireNullable(typ.Elem())) + "]"
	}
	panic(fmt.Sprintf("unregistered Swift wire type: %s", typ))
}

// writeSwiftStruct 生成字段、构造器、CodingKeys 和需要保留显式 null 的编码。
func writeSwiftStruct(source *strings.Builder, name, indent string, fields []swiftField) {
	// 1. 声明属性和公开构造器。
	line := func(format string, args ...any) { fmt.Fprintf(source, indent+format+"\n", args...) }
	line("public struct %s: Codable, Sendable {", name)
	var parameters []string
	for _, field := range fields {
		valueType := swiftOptional(field.valueType, field.optional)
		line("    public var %s: %s", field.name, valueType)
		parameter := field.name + ": " + valueType
		if field.optional {
			parameter += " = nil"
		}
		parameters = append(parameters, parameter)
	}
	if len(fields) == 0 {
		line("    public init() {}")
		line("}\n")
		return
	}
	line("\n    public init(%s) {", strings.Join(parameters, ", "))
	for _, field := range fields {
		line("        self.%s = %s", field.name, field.name)
	}
	line("    }")

	// 2. 对应线上 JSON 键；仅在默认 Codable 会混淆 null 时写定制编解码。
	line("\n    private enum CodingKeys: String, CodingKey {")
	for _, field := range fields {
		line("        case %s = %s", field.name, swiftString(field.key))
	}
	line("    }")
	if slices.ContainsFunc(fields, func(field swiftField) bool {
		return field.optional && (!field.omit || field.valueType == "JSONValue")
	}) {
		line("\n    public init(from decoder: Decoder) throws {")
		line("        let fields = try decoder.container(keyedBy: CodingKeys.self)")
		for _, field := range fields {
			line("        self.%s = %s", field.name, swiftDecodeField(field))
		}
		line("    }")
		line("\n    public func encode(to encoder: Encoder) throws {")
		line("        var fields = encoder.container(keyedBy: CodingKeys.self)")
		for _, field := range fields {
			line("        %s", swiftEncodeField(field, "self."+field.name))
		}
		line("    }")
	}
	line("}\n")
}

// writeSwiftStringEnum 生成保留未知原值的字符串枚举。
func writeSwiftStringEnum(source *strings.Builder, name string, values []string) {
	// 1. 声明已知值与未知值，写出原字符串和枚举值的双向映射。
	fmt.Fprintf(source, "public enum %s: RawRepresentable, Codable, Sendable, Equatable {\n", name)
	for _, value := range values {
		fmt.Fprintf(source, "    case %s\n", swiftEnumCase(value))
	}
	source.WriteString("    case unknownValue(String)\n\n    public init(rawValue: String) {\n        switch rawValue {\n")
	for _, value := range values {
		fmt.Fprintf(source, "        case %s: self = .%s\n", swiftString(value), swiftEnumCase(value))
	}
	source.WriteString("        default: self = .unknownValue(rawValue)\n        }\n    }\n\n    public var rawValue: String {\n        switch self {\n")
	for _, value := range values {
		fmt.Fprintf(source, "        case .%s: %s\n", swiftEnumCase(value), swiftString(value))
	}
	source.WriteString(`        case .unknownValue(let value): value
        }
    }

    public init(from decoder: Decoder) throws {
        self.init(rawValue: try decoder.singleValueContainer().decode(String.self))
    }

    public func encode(to encoder: Encoder) throws {
        var value = encoder.singleValueContainer()
        try value.encode(rawValue)
    }
}

`)
}

// writeSwiftUnion 生成按 kind 分派的条目及未知对象的往返编码。
func writeSwiftUnion(source *strings.Builder, name, kindType string, fields []swiftField, kinds []string) {
	// 1. 将对应 kind 的指针载荷与公共字段分开。
	payloads := make(map[string]swiftField)
	var metadata []swiftField
	for _, field := range fields {
		if field.key == "kind" {
			continue
		}
		if field.pointer && slices.Contains(kinds, field.key) {
			payloads[field.key] = field
		} else {
			metadata = append(metadata, field)
		}
	}
	// 2. 声明每种载荷和可读取的 kind、公共字段。
	fmt.Fprintf(source, "public enum %s: Codable, Sendable {\n", name)
	for _, kind := range kinds {
		var args []string
		if len(metadata) != 0 {
			args = append(args, "Metadata")
		}
		if field, ok := payloads[kind]; ok {
			args = append(args, swiftOptional(field.valueType, field.optional))
		}
		fmt.Fprintf(source, "    case %s%s\n", swiftEnumCase(kind), swiftArguments(args))
	}
	fmt.Fprintf(source, "    case unknown(kind: String, fields: [String: JSONValue])\n\n    public var kind: %s {\n        switch self {\n", kindType)
	for _, kind := range kinds {
		fmt.Fprintf(source, "        case .%s: .%s\n", swiftEnumCase(kind), swiftEnumCase(kind))
	}
	source.WriteString("        case .unknown(let kind, _): .unknownValue(kind)\n        }\n    }\n\n")
	if len(metadata) != 0 {
		source.WriteString("    public var metadata: Metadata? {\n        switch self {\n")
		for _, kind := range kinds {
			binding := "let metadata"
			if _, ok := payloads[kind]; ok {
				binding += ", _"
			}
			fmt.Fprintf(source, "        case .%s(%s): metadata\n", swiftEnumCase(kind), binding)
		}
		source.WriteString("        case .unknown: nil\n        }\n    }\n\n")
		writeSwiftStruct(source, "Metadata", "    ", metadata)
	}

	// 3. 在同一个线上对象内读写公共字段和载荷，未知对象保留原字段。
	source.WriteString("    private enum CodingKeys: String, CodingKey {\n        case kind = \"kind\"\n")
	for _, kind := range kinds {
		if field, ok := payloads[kind]; ok {
			fmt.Fprintf(source, "        case %s = %s\n", field.name, swiftString(field.key))
		}
	}
	fmt.Fprintf(source, "    }\n\n    public init(from decoder: Decoder) throws {\n        let fields = try decoder.container(keyedBy: CodingKeys.self)\n        switch try fields.decode(%s.self, forKey: .kind) {\n", kindType)
	for _, kind := range kinds {
		var args []string
		if len(metadata) != 0 {
			args = append(args, "try Metadata(from: decoder)")
		}
		if field, ok := payloads[kind]; ok {
			args = append(args, swiftDecodeField(field))
		}
		fmt.Fprintf(source, "        case .%s: self = .%s%s\n", swiftEnumCase(kind), swiftEnumCase(kind), swiftArguments(args))
	}
	source.WriteString(`        case .unknownValue(let kind):
            var original = try [String: JSONValue](from: decoder)
            original.removeValue(forKey: "kind")
            self = .unknown(kind: kind, fields: original)
        }
    }

    public func encode(to encoder: Encoder) throws {
        var fields = encoder.container(keyedBy: CodingKeys.self)
        switch self {
`)
	for _, kind := range kinds {
		var args []string
		if len(metadata) != 0 {
			args = append(args, "let metadata")
		}
		field, hasPayload := payloads[kind]
		if hasPayload {
			args = append(args, "let payload")
		}
		fmt.Fprintf(source, "        case .%s%s:\n", swiftEnumCase(kind), swiftArguments(args))
		if len(metadata) != 0 {
			source.WriteString("            try metadata.encode(to: encoder)\n")
		}
		if hasPayload {
			fmt.Fprintf(source, "            %s\n", swiftEncodeField(field, "payload"))
		}
		if len(args) == 0 {
			source.WriteString("            break\n")
		}
	}
	source.WriteString("        case .unknown(_, let original): try original.encode(to: encoder)\n        }\n        try fields.encode(kind, forKey: .kind)\n    }\n}\n\n")
}

// writeSwiftNotifications 生成双向通知的线上 method/params 编解码。
func (p *wireProtocol) writeSwiftNotifications(source *strings.Builder, typeName string, notifications []runtimeprotocol.Notification) {
	// 1. 按线上方法名声明枚举。
	entries := slices.SortedFunc(slices.Values(notifications), func(a, b runtimeprotocol.Notification) int {
		return cmp.Compare(a.Name, b.Name)
	})
	paramTypes := make([]string, len(entries))
	fmt.Fprintf(source, "public enum %s: Codable, Sendable {\n", typeName)
	for index, entry := range entries {
		paramTypes[index] = p.swiftType(entry.Params)
		fmt.Fprintf(source, "    case %s(%s)\n", swiftIdentifier(caseName(entry.Name)), paramTypes[index])
	}

	// 2. 以 method 选择载荷类型；未知通知保留参数和它是否存在。
	source.WriteString(`    case unknown(method: String, params: JSONValue?)

    private enum CodingKeys: String, CodingKey {
        case method = "method"
        case params = "params"
    }

    public init(from decoder: Decoder) throws {
        let fields = try decoder.container(keyedBy: CodingKeys.self)
        let method = try fields.decode(String.self, forKey: .method)
        switch method {
`)
	for index, entry := range entries {
		fmt.Fprintf(source, "        case %s: self = .%s(try fields.decode(%s.self, forKey: .params))\n",
			swiftString(entry.Name), swiftIdentifier(caseName(entry.Name)), paramTypes[index])
	}
	source.WriteString(`        default:
            let params = fields.contains(.params) ? try fields.decode(JSONValue.self, forKey: .params) : nil
            self = .unknown(method: method, params: params)
        }
    }

    public func encode(to encoder: Encoder) throws {
        var fields = encoder.container(keyedBy: CodingKeys.self)
        switch self {
`)
	for _, entry := range entries {
		fmt.Fprintf(source, "        case .%s(let params):\n            try fields.encode(%s, forKey: .method)\n            try fields.encode(params, forKey: .params)\n",
			swiftIdentifier(caseName(entry.Name)), swiftString(entry.Name))
	}
	source.WriteString(`        case .unknown(let method, let params):
            try fields.encode(method, forKey: .method)
            try fields.encodeIfPresent(params, forKey: .params)
        }
    }
}

`)
}

// swiftProtocolSupport 定义所有方法共用的签名和任意 JSON 的编码。
const swiftProtocolSupport = `import Foundation

public struct RPCMethod<Params: Codable & Sendable, Reply: Codable & Sendable>: Sendable {
    public let name: String
}

public enum JSONValue: Codable, Sendable, Equatable {
    case null
    case bool(Bool)
    case integer(Int64)
    case unsignedInteger(UInt64)
    case decimal(Decimal)
    case number(Double)
    case string(String)
    case array([JSONValue])
    case object([String: JSONValue])

    public init(from decoder: Decoder) throws {
        // 1. 先读取布尔值、字符串和完整的 64 位整数。
        let value = try decoder.singleValueContainer()
        if value.decodeNil() { self = .null }
        else if let bool = try? value.decode(Bool.self) { self = .bool(bool) }
        else if let string = try? value.decode(String.self) { self = .string(string) }
        else if let integer = try? value.decode(Int64.self) { self = .integer(integer) }
        else if let integer = try? value.decode(UInt64.self) { self = .unsignedInteger(integer) }
        // 2. 再读取其他数字及嵌套 JSON。
        else if let decimal = try? value.decode(Decimal.self) { self = .decimal(decimal) }
        else if let number = try? value.decode(Double.self) { self = .number(number) }
        else if let array = try? value.decode([JSONValue].self) { self = .array(array) }
        else { self = .object(try value.decode([String: JSONValue].self)) }
    }

    public func encode(to encoder: Encoder) throws {
        // 1. 将值按原来的 JSON 类型写回。
        var value = encoder.singleValueContainer()
        switch self {
        case .null: try value.encodeNil()
        case .bool(let bool): try value.encode(bool)
        case .integer(let integer): try value.encode(integer)
        case .unsignedInteger(let integer): try value.encode(integer)
        case .decimal(let decimal): try value.encode(decimal)
        case .number(let number): try value.encode(number)
        case .string(let string): try value.encode(string)
        case .array(let array): try value.encode(array)
        case .object(let object): try value.encode(object)
        }
    }
}

`

func swiftArguments(args []string) string {
	if len(args) == 0 {
		return ""
	}
	return "(" + strings.Join(args, ", ") + ")"
}

func swiftOptional(name string, optional bool) string {
	if optional {
		return name + "?"
	}
	return name
}

func swiftDecodeField(field swiftField) string {
	if field.optional && field.valueType == "JSONValue" {
		return fmt.Sprintf("fields.contains(.%s) ? try fields.decode(JSONValue.self, forKey: .%s) : nil", field.name, field.name)
	}
	decode := "decode"
	if field.optional {
		decode = "decodeIfPresent"
	}
	return fmt.Sprintf("try fields.%s(%s.self, forKey: .%s)", decode, field.valueType, field.name)
}

func swiftEncodeField(field swiftField, value string) string {
	encode := "encode"
	if field.omit {
		encode = "encodeIfPresent"
	}
	return fmt.Sprintf("try fields.%s(%s, forKey: .%s)", encode, value, field.name)
}

func swiftEnumCase(value string) string {
	if value == "" {
		return "empty"
	}
	return swiftIdentifier(caseName(value))
}

func swiftIdentifier(name string) string {
	switch name {
	case "Any", "Protocol", "Self", "Type", "actor", "as", "associatedtype", "break", "case", "catch", "class", "continue", "default", "defer", "do", "else", "enum", "extension", "fallthrough", "false", "fileprivate", "for", "func", "guard", "if", "import", "in", "init", "inout", "internal", "is", "let", "nil", "open", "operator", "private", "protocol", "public", "repeat", "return", "self", "static", "struct", "subscript", "super", "switch", "throw", "throws", "true", "try", "typealias", "var", "where", "while":
		return "`" + name + "`"
	default:
		return name
	}
}

func swiftString(value string) string {
	// 1. 使用 Swift 的原生 Unicode 转义写入控制字符，保留 JSON 键和常量原值。
	var source strings.Builder
	source.WriteByte('"')
	for _, character := range value {
		switch character {
		case '"', '\\':
			source.WriteByte('\\')
			source.WriteRune(character)
		default:
			if character < 0x20 || character == 0x7f {
				source.WriteString("\\u{" + strconv.FormatInt(int64(character), 16) + "}")
			} else {
				source.WriteRune(character)
			}
		}
	}
	source.WriteByte('"')
	return source.String()
}
