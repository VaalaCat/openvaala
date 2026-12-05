package main

import (
	"cmp"
	"encoding"
	"encoding/json"
	"fmt"
	"go/constant"
	"go/types"
	"maps"
	"reflect"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/VaalaCat/openvaala/pkg/dao"
	"github.com/VaalaCat/openvaala/pkg/defs"
	"github.com/VaalaCat/openvaala/pkg/runtimeprotocol"
	"golang.org/x/tools/go/packages"
)

// swiftProtocol 保存从协议表发现的线上类型和 Swift 声明名。
type swiftProtocol struct {
	types map[reflect.Type]string
	names map[string]reflect.Type
}

type swiftField struct {
	name, key, valueType string
	optional, omit       bool
	pointer              bool
}

// generateSwiftProtocol 遍历线上类型，按顺序写出方法、通知和类型声明。
func generateSwiftProtocol() (string, error) {
	// 1. 从方法、通知和线上帧发现所有可达类型。
	protocol := swiftProtocol{types: make(map[reflect.Type]string), names: make(map[string]reflect.Type)}
	var source strings.Builder
	source.WriteString(generatedHeader)
	source.WriteString(swiftProtocolSupport)
	fmt.Fprintf(&source, "public let runtimeProtocolVersion = %s\n\n", swiftString(runtimeprotocol.ProtocolVersion))
	source.WriteString("public enum RuntimeMethods {\n")
	methods := slices.SortedFunc(slices.Values(runtimeprotocol.Methods), func(a, b runtimeprotocol.Method) int {
		return cmp.Compare(a.Name, b.Name)
	})
	for _, method := range methods {
		params, paramsNullable, err := protocol.getType(method.Params)
		if err != nil {
			return "", fmt.Errorf("%s params: %w", method.Name, err)
		}
		// 处理函数成功时返回的结构体指针不是可空的 Reply；非指针集合保留其线上 null。
		reply, nullable, err := protocol.getType(method.Result)
		if err != nil {
			return "", fmt.Errorf("%s result: %w", method.Name, err)
		}
		fmt.Fprintf(&source, "    public static let %s = RPCMethod<%s, %s>(name: %s)\n",
			swiftIdentifier(swiftCaseName(method.Name)), swiftOptional(params, paramsNullable),
			swiftOptional(reply, nullable && method.Result.Kind() != reflect.Pointer), swiftString(method.Name))
	}
	source.WriteString("}\n\n")
	if err := protocol.writeNotifications(&source, "ServerNotification", runtimeprotocol.ServerNotifications); err != nil {
		return "", err
	}
	if err := protocol.writeNotifications(&source, "ClientNotification", runtimeprotocol.ClientNotifications); err != nil {
		return "", err
	}
	for _, frame := range []reflect.Type{reflect.TypeFor[runtimeprotocol.JSONRPCRequest](), reflect.TypeFor[runtimeprotocol.JSONRPCMessage]()} {
		if _, _, err := protocol.getType(frame); err != nil {
			return "", err
		}
	}

	// 2. 读取可达字符串类型的 Go 常量，按包和 Swift 名称输出类型。
	enums, err := protocol.getStringEnums()
	if err != nil {
		return "", err
	}
	for _, typ := range slices.SortedFunc(maps.Keys(protocol.types), func(a, b reflect.Type) int {
		return cmp.Or(cmp.Compare(a.PkgPath(), b.PkgPath()), cmp.Compare(protocol.types[a], protocol.types[b]))
	}) {
		name := protocol.types[typ]
		if typ.Kind() == reflect.Struct {
			fields, err := protocol.getFields(typ)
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
			valueType, _, err := protocol.getUnderlyingType(typ)
			if err != nil {
				return "", err
			}
			fmt.Fprintf(&source, "public typealias %s = %s\n\n", name, valueType)
		}
	}
	return source.String(), nil
}

// getType 返回线上 Swift 类型和可空性，并登记引用到的命名声明。
func (p *swiftProtocol) getType(typ reflect.Type) (string, bool, error) {
	// 1. 处理指针、专用 JSON 编码及同形日志记录。
	switch typ {
	case reflect.TypeFor[json.RawMessage]():
		return "JSONValue", false, nil
	case reflect.TypeFor[time.Time]():
		return "String", false, nil
	case reflect.TypeFor[dao.LoggedItem]():
		typ = reflect.TypeFor[runtimeprotocol.LoggedItem]()
	}
	if typ.Kind() == reflect.Pointer {
		name, _, err := p.getType(typ.Elem())
		return name, true, err
	}
	if typ.Name() == "" || typ.PkgPath() == "" {
		return p.getUnderlyingType(typ)
	}
	if reflect.PointerTo(typ).Implements(reflect.TypeFor[json.Marshaler]()) ||
		reflect.PointerTo(typ).Implements(reflect.TypeFor[encoding.TextMarshaler]()) {
		return "", false, fmt.Errorf("%s has a custom JSON encoding", typ)
	}

	// 2. 登记命名类型，再遍历其字段或容器元素。
	nullable := typ.Kind() == reflect.Slice || typ.Kind() == reflect.Map
	if name, ok := p.types[typ]; ok {
		return name, nullable, nil
	}
	name := typ.Name()
	if base, arguments, ok := strings.Cut(name, "["); ok {
		// 协议的 RecordCursor 以命名 ID 实例化；每种 ID 生成一个具体游标。
		name = base
		for _, argument := range strings.Split(strings.TrimSuffix(arguments, "]"), ",") {
			name += swiftUpperFirst(argument[strings.LastIndexByte(argument, '.')+1:])
		}
	}
	name = swiftIdentifier(name)
	if other, ok := p.names[name]; ok {
		return "", false, fmt.Errorf("Swift type %s names both %s and %s", name, other, typ)
	}
	p.types[typ], p.names[name] = name, typ
	if typ.Kind() == reflect.Struct {
		_, err := p.getFields(typ)
		return name, nullable, err
	}
	_, _, err := p.getUnderlyingType(typ)
	return name, nullable, err
}

// getUnderlyingType 将 Go 标量和容器映射成 Swift 的线上类型。
func (p *swiftProtocol) getUnderlyingType(typ reflect.Type) (string, bool, error) {
	// 1. 映射标量及任意 JSON。
	switch typ.Kind() {
	case reflect.Bool:
		return "Bool", false, nil
	case reflect.String:
		return "String", false, nil
	case reflect.Int, reflect.Int8, reflect.Int16, reflect.Int32, reflect.Int64:
		return swiftUpperFirst(typ.Kind().String()), false, nil
	case reflect.Uint, reflect.Uint8, reflect.Uint16, reflect.Uint32, reflect.Uint64:
		return "UInt" + strings.TrimPrefix(typ.Kind().String(), "uint"), false, nil
	case reflect.Float32:
		return "Float", false, nil
	case reflect.Float64:
		return "Double", false, nil
	case reflect.Interface:
		return "JSONValue", false, nil
	}

	// 2. 递归映射容器元素，保留可空的元素及容器。
	switch typ.Kind() {
	case reflect.Slice:
		if typ.Elem() == reflect.TypeFor[byte]() {
			return "Data", true, nil
		}
		fallthrough
	case reflect.Array:
		element, nullable, err := p.getType(typ.Elem())
		return "[" + swiftOptional(element, nullable) + "]", typ.Kind() == reflect.Slice, err
	case reflect.Map:
		if typ.Key().Kind() != reflect.String {
			return "", false, fmt.Errorf("unsupported JSON map key: %s", typ.Key())
		}
		element, nullable, err := p.getType(typ.Elem())
		return "[String: " + swiftOptional(element, nullable) + "]", true, err
	}
	return "", false, fmt.Errorf("unsupported Swift wire type: %s", typ)
}

// getFields 按 JSON 标签展开匿名字段，选择同名线上字段并登记其类型。
func (p *swiftProtocol) getFields(typ reflect.Type) ([]swiftField, error) {
	type candidate struct {
		field        reflect.StructField
		key          string
		depth        int
		tagged, omit bool
	}
	// 1. 展开未命名的嵌入结构体，收集线上字段。
	var candidates []candidate
	var collect func(reflect.Type, int) error
	collect = func(typ reflect.Type, depth int) error {
		for field := range typ.Fields() {
			tag := field.Tag.Get("json")
			if tag == "-" || (!field.IsExported() && !field.Anonymous) {
				continue
			}
			key, options, _ := strings.Cut(tag, ",")
			tags := strings.Split(options, ",")
			if key == "" && field.Anonymous && field.Type.Kind() == reflect.Struct {
				if err := collect(field.Type, depth+1); err != nil {
					return err
				}
				continue
			}
			if !field.IsExported() {
				continue
			}
			if key == "" && field.Anonymous && field.Type.Kind() == reflect.Pointer && field.Type.Elem().Kind() == reflect.Struct {
				return fmt.Errorf("%s.%s embeds an anonymous pointer", typ, field.Name)
			}
			if slices.Contains(tags, "string") {
				return fmt.Errorf("%s.%s uses json ,string", typ, field.Name)
			}
			tagged := key != ""
			if !tagged {
				key = field.Name
			}
			candidates = append(candidates, candidate{
				field: field, key: key, depth: depth, tagged: tagged,
				omit: slices.Contains(tags, "omitempty") || slices.Contains(tags, "omitzero"),
			})
		}
		return nil
	}
	if err := collect(typ, 0); err != nil {
		return nil, err
	}

	// 2. 选择最浅的字段；同一深度时显式标签优先，同优先级冲突时不生成该键。
	selected := make(map[string]int)
	ambiguous := make(map[string]bool)
	for index, field := range candidates {
		previous, ok := selected[field.key]
		if !ok || field.depth < candidates[previous].depth ||
			(field.depth == candidates[previous].depth && field.tagged && !candidates[previous].tagged) {
			selected[field.key] = index
			ambiguous[field.key] = false
		} else if field.depth == candidates[previous].depth && field.tagged == candidates[previous].tagged {
			ambiguous[field.key] = true
		}
	}
	fields := make([]swiftField, 0, len(selected))
	for index, field := range candidates {
		if selected[field.key] != index || ambiguous[field.key] {
			continue
		}
		name, nullable, err := p.getType(field.field.Type)
		if err != nil {
			return nil, fmt.Errorf("%s.%s: %w", typ, field.field.Name, err)
		}
		fields = append(fields, swiftField{
			name: swiftIdentifier(swiftLowerFirst(field.field.Name)), key: field.key, valueType: name,
			optional: nullable || field.omit, omit: field.omit,
			pointer: field.field.Type.Kind() == reflect.Pointer,
		})
	}
	return fields, nil
}

// getStringEnums 从可达包的作用域收集命名字符串类型的常量值。
func (p *swiftProtocol) getStringEnums() (map[reflect.Type][]string, error) {
	// 1. 加载可达字符串声明所在的包。
	stringTypes := make(map[string]map[string]reflect.Type)
	for typ := range p.types {
		if typ.Kind() == reflect.String {
			if stringTypes[typ.PkgPath()] == nil {
				stringTypes[typ.PkgPath()] = make(map[string]reflect.Type)
			}
			stringTypes[typ.PkgPath()][typ.Name()] = typ
		}
	}
	loaded, err := packages.Load(&packages.Config{Mode: packages.NeedName | packages.NeedTypes}, slices.Sorted(maps.Keys(stringTypes))...)
	if err != nil {
		return nil, fmt.Errorf("load Swift string enums: %w", err)
	}

	// 2. 按类型记录常量值，合并值相同的常量。
	enums := make(map[reflect.Type][]string)
	for _, pkg := range loaded {
		if len(pkg.Errors) > 0 {
			return nil, fmt.Errorf("load Swift string enums from %s: %w", pkg.PkgPath, pkg.Errors[0])
		}
		for _, name := range pkg.Types.Scope().Names() {
			enumConstant, ok := pkg.Types.Scope().Lookup(name).(*types.Const)
			if !ok || enumConstant.Val().Kind() != constant.String {
				continue
			}
			enumType, ok := types.Unalias(enumConstant.Type()).(*types.Named)
			if !ok || enumType.Obj().Pkg().Path() != pkg.PkgPath {
				continue
			}
			if typ := stringTypes[pkg.PkgPath][enumType.Obj().Name()]; typ != nil {
				enums[typ] = append(enums[typ], constant.StringVal(enumConstant.Val()))
			}
		}
	}
	for typ, values := range enums {
		slices.Sort(values)
		enums[typ] = slices.Compact(values)
	}
	return enums, nil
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

// writeNotifications 生成双向通知的线上 method/params 编解码。
func (p *swiftProtocol) writeNotifications(source *strings.Builder, typeName string, notifications []runtimeprotocol.Notification) error {
	// 1. 登记通知载荷类型，并按线上方法名声明枚举。
	entries := slices.SortedFunc(slices.Values(notifications), func(a, b runtimeprotocol.Notification) int {
		return cmp.Compare(a.Name, b.Name)
	})
	paramTypes := make([]string, len(entries))
	fmt.Fprintf(source, "public enum %s: Codable, Sendable {\n", typeName)
	for index, entry := range entries {
		name, _, err := p.getType(entry.Params)
		if err != nil {
			return fmt.Errorf("notification %s params: %w", entry.Name, err)
		}
		paramTypes[index] = name
		fmt.Fprintf(source, "    case %s(%s)\n", swiftIdentifier(swiftCaseName(entry.Name)), name)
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
			swiftString(entry.Name), swiftIdentifier(swiftCaseName(entry.Name)), paramTypes[index])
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
			swiftIdentifier(swiftCaseName(entry.Name)), swiftString(entry.Name))
	}
	source.WriteString(`        case .unknown(let method, let params):
            try fields.encode(method, forKey: .method)
            try fields.encodeIfPresent(params, forKey: .params)
        }
    }
}

`)
	return nil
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

func swiftLowerFirst(name string) string {
	end := 0
	for end < len(name) && name[end] >= 'A' && name[end] <= 'Z' {
		end++
	}
	if end > 1 && end < len(name) && name[end] >= 'a' && name[end] <= 'z' {
		end--
	}
	return strings.ToLower(name[:end]) + name[end:]
}

func swiftUpperFirst(name string) string {
	return strings.ToUpper(name[:1]) + name[1:]
}

func swiftCaseName(name string) string {
	parts := strings.FieldsFunc(name, func(character rune) bool {
		return character == '/' || character == '_' || character == '-'
	})
	for index := 1; index < len(parts); index++ {
		parts[index] = swiftUpperFirst(parts[index])
	}
	return swiftLowerFirst(strings.Join(parts, ""))
}

func swiftEnumCase(value string) string {
	if value == "" {
		return "empty"
	}
	return swiftIdentifier(swiftCaseName(value))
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
