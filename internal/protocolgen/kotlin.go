package main

import (
	"cmp"
	"encoding/json"
	"fmt"
	"maps"
	"reflect"
	"slices"
	"strings"
	"time"

	"github.com/VaalaCat/openvaala/pkg/defs"
	"github.com/VaalaCat/openvaala/pkg/runtimeprotocol"
)

// kotlinPackage 是生成的 Kotlin 协议包名；联合类型和通知体内用它写全限定名，避免被嵌套类遮住。
const kotlinPackage = "cat.vaala.openvaala.protocol"

const (
	kotlinULongAnnotation   = "@Serializable(with = ULongAsJsonNumberSerializer::class) "
	kotlinBase64Annotation  = "@Serializable(with = Base64ByteArraySerializer::class) "
	kotlinPresentAnnotation = "@Serializable(with = PresentJsonElementSerializer::class) "
)

// kotlinReservedNames 是生成代码引用的 Kotlin 内建名、显式导入名和支持声明名，协议类型不能与之重名。
var kotlinReservedNames = []string{
	"String", "Int", "Long", "ULong", "Double", "Float", "Boolean", "List", "Map", "Any", "Unit", "Nothing", "ByteArray",
	"JsonElement", "JsonObject", "Result", "Json", "JsonDecoder", "JsonEncoder", "JsonNull", "JsonPrimitive", "JsonUnquotedLiteral",
	"EncodeDefault", "ExperimentalSerializationApi", "KSerializer", "SerialName", "Serializable", "SerializationException",
	"ListSerializer", "MapSerializer", "PrimitiveKind", "PrimitiveSerialDescriptor", "SerialDescriptor", "Decoder", "Encoder",
	"RuntimeJson", "RPCMethod", "RuntimeMethods", "ULongAsJsonNumberSerializer", "PresentJsonElementSerializer",
	"Base64ByteArraySerializer", "ServerNotification", "ClientNotification",
}

// kotlinProtocol 在已发现的线上类型上记录哪些字符串类型生成 value class。
type kotlinProtocol struct {
	*wireProtocol
	stringEnums map[reflect.Type][]string
}

// generateKotlinProtocol 遍历线上类型，按 Swift 相同的顺序写出 Kotlin 方法表、通知和类型声明。
func generateKotlinProtocol() (string, error) {
	// 1. 发现线上类型，拒绝与生成代码用到的名字重名。
	wire, err := discoverWireProtocol()
	if err != nil {
		return "", err
	}
	enums, err := wire.getStringEnums()
	if err != nil {
		return "", err
	}
	protocol := &kotlinProtocol{wireProtocol: wire, stringEnums: enums}
	for name := range protocol.names {
		if slices.Contains(kotlinReservedNames, name) {
			return "", fmt.Errorf("Kotlin type %s clashes with a name the generated code uses", name)
		}
	}

	// 2. 写文件头、支持代码和方法表。
	var source strings.Builder
	source.WriteString(generatedHeader)
	source.WriteString(kotlinProtocolSupport)
	fmt.Fprintf(&source, "const val runtimeProtocolVersion = %s\n\n", kotlinString(runtimeprotocol.ProtocolVersion))
	source.WriteString("object RuntimeMethods {\n")
	methods := slices.SortedFunc(slices.Values(runtimeprotocol.Methods), func(a, b runtimeprotocol.Method) int {
		return cmp.Compare(a.Name, b.Name)
	})
	for _, method := range methods {
		// 处理函数成功时返回的结构体指针不是可空的 Reply；非指针集合保留其线上 null。
		fmt.Fprintf(&source, "    val %s = RPCMethod(%s, %s, %s)\n",
			kotlinIdentifier(caseName(method.Name)), kotlinString(method.Name),
			kotlinNullableSerializer(protocol.kotlinSerializer(method.Params, ""), isWireNullable(method.Params)),
			kotlinNullableSerializer(protocol.kotlinSerializer(method.Result, ""), isWireNullable(method.Result) && method.Result.Kind() != reflect.Pointer))
	}
	source.WriteString("}\n\n")
	protocol.writeKotlinNotifications(&source, "ServerNotification", runtimeprotocol.ServerNotifications)
	protocol.writeKotlinNotifications(&source, "ClientNotification", runtimeprotocol.ClientNotifications)

	// 3. 按包和名称输出类型。
	for _, typ := range slices.SortedFunc(maps.Keys(protocol.types), func(a, b reflect.Type) int {
		return cmp.Or(cmp.Compare(a.PkgPath(), b.PkgPath()), cmp.Compare(protocol.types[a], protocol.types[b]))
	}) {
		name := protocol.types[typ]
		switch {
		case typ == reflect.TypeFor[defs.Item]():
			if err := protocol.writeKotlinUnion(&source, name, "ItemKind", typ, enums[reflect.TypeFor[defs.ItemKind]()]); err != nil {
				return "", err
			}
		case typ == reflect.TypeFor[defs.Content]():
			if err := protocol.writeKotlinUnion(&source, name, "ContentKind", typ, enums[reflect.TypeFor[defs.ContentKind]()]); err != nil {
				return "", err
			}
		case typ.Kind() == reflect.Struct:
			fields, err := protocol.getFields(typ)
			if err != nil {
				return "", err
			}
			protocol.writeKotlinStruct(&source, name, "", "", fields)
		case len(enums[typ]) > 0:
			writeKotlinStringEnum(&source, name, enums[typ])
		default:
			fmt.Fprintf(&source, "typealias %s = %s\n\n", name, protocol.kotlinUnderlyingType(typ, "", false))
		}
	}
	return source.String(), nil
}

// kotlinType 返回线上类型的 Kotlin 类型（不含外层可空标记），无符号整数和字节串带序列化器注解。
func (p *kotlinProtocol) kotlinType(typ reflect.Type, qualifier string) string {
	switch typ {
	case reflect.TypeFor[json.RawMessage]():
		return "JsonElement"
	case reflect.TypeFor[time.Time]():
		return "String"
	}
	typ = resolveWireType(typ)
	if typ.Kind() == reflect.Pointer {
		return p.kotlinType(typ.Elem(), qualifier)
	}
	if name, ok := p.types[typ]; ok {
		return kotlinTypeAnnotation(typ) + qualifier + name
	}
	return p.kotlinUnderlyingType(typ, qualifier, true)
}

// kotlinUnderlyingType 将 Go 标量和容器映射成 Kotlin 线上类型。
func (p *kotlinProtocol) kotlinUnderlyingType(typ reflect.Type, qualifier string, annotate bool) string {
	switch typ.Kind() {
	case reflect.Bool:
		return "Boolean"
	case reflect.String:
		return "String"
	case reflect.Int8, reflect.Int16, reflect.Int32:
		return "Int"
	case reflect.Int, reflect.Int64:
		return "Long"
	case reflect.Uint, reflect.Uint8, reflect.Uint16, reflect.Uint32, reflect.Uint64:
		if annotate {
			return kotlinULongAnnotation + "ULong"
		}
		return "ULong"
	case reflect.Float32:
		return "Float"
	case reflect.Float64:
		return "Double"
	case reflect.Interface:
		return "JsonElement"
	case reflect.Slice, reflect.Array:
		if typ.Kind() == reflect.Slice && typ.Elem() == reflect.TypeFor[byte]() {
			if annotate {
				return kotlinBase64Annotation + "ByteArray"
			}
			return "ByteArray"
		}
		return "List<" + kotlinNullable(p.kotlinType(typ.Elem(), qualifier), isWireNullable(typ.Elem())) + ">"
	case reflect.Map:
		return "Map<String, " + kotlinNullable(p.kotlinType(typ.Elem(), qualifier), isWireNullable(typ.Elem())) + ">"
	}
	panic(fmt.Sprintf("unregistered Kotlin wire type: %s", typ))
}

// kotlinSerializer 返回线上类型（不含外层可空）的 KSerializer 表达式。
func (p *kotlinProtocol) kotlinSerializer(typ reflect.Type, qualifier string) string {
	// 1. 专用编码和已登记的命名类型。
	switch typ {
	case reflect.TypeFor[json.RawMessage]():
		return "JsonElement.serializer()"
	case reflect.TypeFor[time.Time]():
		return "String.serializer()"
	}
	typ = resolveWireType(typ)
	if typ.Kind() == reflect.Pointer {
		return p.kotlinSerializer(typ.Elem(), qualifier)
	}
	if name, ok := p.types[typ]; ok {
		switch typ {
		case reflect.TypeFor[defs.Item](), reflect.TypeFor[defs.Content]():
			return qualifier + name + ".Serializer"
		}
		if typ.Kind() == reflect.Struct || typ.Kind() == reflect.String && p.isKotlinStringEnum(typ) {
			return qualifier + name + ".serializer()"
		}
	}

	// 2. 标量和容器。
	switch typ.Kind() {
	case reflect.Bool:
		return "Boolean.serializer()"
	case reflect.String:
		return "String.serializer()"
	case reflect.Int8, reflect.Int16, reflect.Int32:
		return "Int.serializer()"
	case reflect.Int, reflect.Int64:
		return "Long.serializer()"
	case reflect.Uint, reflect.Uint8, reflect.Uint16, reflect.Uint32, reflect.Uint64:
		return "ULongAsJsonNumberSerializer"
	case reflect.Float32:
		return "Float.serializer()"
	case reflect.Float64:
		return "Double.serializer()"
	case reflect.Interface:
		return "JsonElement.serializer()"
	case reflect.Slice, reflect.Array:
		if typ.Kind() == reflect.Slice && typ.Elem() == reflect.TypeFor[byte]() {
			return "Base64ByteArraySerializer"
		}
		return "ListSerializer(" + kotlinNullableSerializer(p.kotlinSerializer(typ.Elem(), qualifier), isWireNullable(typ.Elem())) + ")"
	case reflect.Map:
		return "MapSerializer(String.serializer(), " + kotlinNullableSerializer(p.kotlinSerializer(typ.Elem(), qualifier), isWireNullable(typ.Elem())) + ")"
	}
	panic(fmt.Sprintf("unregistered Kotlin wire type: %s", typ))
}

// isKotlinStringEnum 判断命名字符串类型是否声明了常量（生成 value class 而不是 typealias）。
func (p *kotlinProtocol) isKotlinStringEnum(typ reflect.Type) bool {
	return p.stringEnums[typ] != nil
}

// writeKotlinStruct 生成带 SerialName 的 data class；没有字段时生成 data object。
func (p *kotlinProtocol) writeKotlinStruct(source *strings.Builder, name, indent, qualifier string, fields []wireField) {
	line := func(format string, args ...any) { fmt.Fprintf(source, indent+format+"\n", args...) }
	line("@Serializable")
	if len(fields) == 0 {
		line("data object %s\n", name)
		return
	}
	line("data class %s(", name)
	for _, field := range fields {
		annotations := "@SerialName(" + kotlinString(field.key) + ") "
		if field.omit {
			annotations += "@EncodeDefault(EncodeDefault.Mode.NEVER) "
		}
		valueType := p.kotlinType(field.typ, qualifier)
		if field.optional {
			if valueType == "JsonElement" {
				valueType = kotlinPresentAnnotation + valueType
			}
			valueType += "? = null"
		}
		line("    %sval %s: %s,", annotations, kotlinIdentifier(field.name), valueType)
	}
	line(")\n")
}

// writeKotlinStringEnum 生成保留未知原值的字符串 value class，伴生对象列出已知值。
func writeKotlinStringEnum(source *strings.Builder, name string, values []string) {
	fmt.Fprintf(source, "@Serializable\n@JvmInline\nvalue class %s(val rawValue: String) {\n    companion object {\n", name)
	for _, value := range values {
		fmt.Fprintf(source, "        val %s = %s(%s)\n", kotlinConstantName(value), name, kotlinString(value))
	}
	source.WriteString("    }\n}\n\n")
}

// writeKotlinUnion 生成按 kind 分派的 sealed interface 和保留未知对象原字段的序列化器。
func (p *kotlinProtocol) writeKotlinUnion(source *strings.Builder, name, kindType string, typ reflect.Type, kinds []string) error {
	// 1. 将对应 kind 的指针载荷与公共字段分开。
	fields, err := p.getFields(typ)
	if err != nil {
		return err
	}
	payloads := make(map[string]wireField)
	var metadata []wireField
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
	for _, kind := range kinds {
		if caseName := kotlinConstantName(kind); caseName == "Unknown" || caseName == "Metadata" || caseName == "Serializer" {
			return fmt.Errorf("%s kind %q clashes with a generated nested declaration", name, kind)
		}
	}
	qualified := kotlinPackage + "."

	// 2. 声明每种 kind 的 data class、未知对象和公共字段。
	fmt.Fprintf(source, "@Serializable(with = %s.Serializer::class)\nsealed interface %s {\n    val kind: %s%s\n", name, name, qualified, kindType)
	if len(metadata) != 0 {
		source.WriteString("    val metadata: Metadata?\n")
	}
	source.WriteString("\n")
	for _, kind := range kinds {
		var parameters []string
		if len(metadata) != 0 {
			parameters = append(parameters, "override val metadata: Metadata")
		}
		if field, ok := payloads[kind]; ok {
			parameters = append(parameters, "val payload: "+p.kotlinType(field.typ, qualified)+"?")
		}
		fmt.Fprintf(source, "    data class %s(%s) : %s {\n        override val kind: %s%s get() = %s%s.%s\n    }\n\n",
			kotlinConstantName(kind), strings.Join(parameters, ", "), name, qualified, kindType, qualified, kindType, kotlinConstantName(kind))
	}
	fmt.Fprintf(source, "    data class Unknown(val rawKind: String, val fields: JsonObject) : %s {\n        override val kind: %s%s get() = %s%s(rawKind)\n", name, qualified, kindType, qualified, kindType)
	if len(metadata) != 0 {
		source.WriteString("        override val metadata: Metadata? get() = null\n")
	}
	source.WriteString("    }\n\n")
	if len(metadata) != 0 {
		p.writeKotlinStruct(source, "Metadata", "    ", qualified, metadata)
	}

	// 3. 在同一个线上对象内读写公共字段和载荷，未知对象原样保留字段。
	fmt.Fprintf(source, `    object Serializer : KSerializer<%s> {
        override val descriptor: SerialDescriptor = buildClassSerialDescriptor(%s)

        override fun deserialize(decoder: Decoder): %s {
            val json = (decoder as JsonDecoder).json
            val fields = decoder.decodeJsonElement().jsonObject
            val rawKind = fields["kind"]?.jsonPrimitive?.content ?: throw SerializationException("%s has no kind")
            return when (rawKind) {
`, name, kotlinString(qualified+name), name, name)
	for _, kind := range kinds {
		var arguments []string
		if len(metadata) != 0 {
			arguments = append(arguments, "json.decodeFromJsonElement(Metadata.serializer(), fields)")
		}
		if field, ok := payloads[kind]; ok {
			arguments = append(arguments, fmt.Sprintf("fields[%s]?.let { json.decodeFromJsonElement(%s.nullable, it) }", kotlinString(field.key), p.kotlinSerializer(field.typ, qualified)))
		}
		fmt.Fprintf(source, "                %s -> %s(%s)\n", kotlinString(kind), kotlinConstantName(kind), strings.Join(arguments, ", "))
	}
	fmt.Fprintf(source, `                else -> Unknown(rawKind, JsonObject(fields - "kind"))
            }
        }

        override fun serialize(encoder: Encoder, value: %s) {
            val json = (encoder as JsonEncoder).json
            val fields: Map<String, JsonElement> = when (value) {
`, name)
	for _, kind := range kinds {
		fmt.Fprintf(source, "                is %s -> buildMap {\n", kotlinConstantName(kind))
		if len(metadata) != 0 {
			source.WriteString("                    putAll(json.encodeToJsonElement(Metadata.serializer(), value.metadata).jsonObject)\n")
		}
		if field, ok := payloads[kind]; ok {
			fmt.Fprintf(source, "                    value.payload?.let { put(%s, json.encodeToJsonElement(%s, it)) }\n", kotlinString(field.key), p.kotlinSerializer(field.typ, qualified))
		}
		source.WriteString("                }\n")
	}
	source.WriteString(`                is Unknown -> value.fields
            }
            encoder.encodeJsonElement(JsonObject(fields + ("kind" to JsonPrimitive(value.kind.rawValue))))
        }
    }
}

`)
	return nil
}

// writeKotlinNotifications 生成双向通知的 sealed interface 和线上 method/params 序列化器。
func (p *kotlinProtocol) writeKotlinNotifications(source *strings.Builder, typeName string, notifications []runtimeprotocol.Notification) {
	// 1. 每个方法一个 data class，未知通知区分缺少 params 和 params 为 null。
	entries := slices.SortedFunc(slices.Values(notifications), func(a, b runtimeprotocol.Notification) int {
		return cmp.Compare(a.Name, b.Name)
	})
	qualified := kotlinPackage + "."
	fmt.Fprintf(source, "@Serializable(with = %s.Serializer::class)\nsealed interface %s {\n    val method: String\n\n", typeName, typeName)
	for _, entry := range entries {
		fmt.Fprintf(source, "    data class %s(val params: %s) : %s {\n        override val method: String get() = %s\n    }\n\n",
			kotlinConstantName(entry.Name), p.kotlinType(entry.Params, qualified), typeName, kotlinString(entry.Name))
	}
	fmt.Fprintf(source, "    data class Unknown(override val method: String, val params: JsonElement?) : %s\n\n", typeName)

	// 2. 以 method 选择载荷类型。
	fmt.Fprintf(source, `    object Serializer : KSerializer<%s> {
        override val descriptor: SerialDescriptor = buildClassSerialDescriptor(%s)

        override fun deserialize(decoder: Decoder): %s {
            val json = (decoder as JsonDecoder).json
            val fields = decoder.decodeJsonElement().jsonObject
            val method = fields["method"]?.jsonPrimitive?.content ?: throw SerializationException("%s has no method")
            return when (method) {
`, typeName, kotlinString(qualified+typeName), typeName, typeName)
	for _, entry := range entries {
		fmt.Fprintf(source, "                %s -> %s(json.decodeFromJsonElement(%s, fields[\"params\"] ?: JsonNull))\n",
			kotlinString(entry.Name), kotlinConstantName(entry.Name), p.kotlinSerializer(entry.Params, qualified))
	}
	fmt.Fprintf(source, `                else -> Unknown(method, fields["params"])
            }
        }

        override fun serialize(encoder: Encoder, value: %s) {
            val json = (encoder as JsonEncoder).json
            val params: JsonElement? = when (value) {
`, typeName)
	for _, entry := range entries {
		fmt.Fprintf(source, "                is %s -> json.encodeToJsonElement(%s, value.params)\n", kotlinConstantName(entry.Name), p.kotlinSerializer(entry.Params, qualified))
	}
	source.WriteString(`                is Unknown -> value.params
            }
            encoder.encodeJsonElement(JsonObject(buildMap {
                put("method", JsonPrimitive(value.method))
                params?.let { put("params", it) }
            }))
        }
    }
}

`)
}

// kotlinProtocolSupport 定义 JSON 配置、方法签名和无损数字、字节串、任意 JSON 的序列化器。
const kotlinProtocolSupport = `@file:OptIn(ExperimentalSerializationApi::class)

package cat.vaala.openvaala.protocol

import kotlinx.serialization.EncodeDefault
import kotlinx.serialization.ExperimentalSerializationApi
import kotlinx.serialization.KSerializer
import kotlinx.serialization.SerialName
import kotlinx.serialization.Serializable
import kotlinx.serialization.SerializationException
import kotlinx.serialization.builtins.ListSerializer
import kotlinx.serialization.builtins.MapSerializer
import kotlinx.serialization.builtins.nullable
import kotlinx.serialization.builtins.serializer
import kotlinx.serialization.descriptors.PrimitiveKind
import kotlinx.serialization.descriptors.PrimitiveSerialDescriptor
import kotlinx.serialization.descriptors.SerialDescriptor
import kotlinx.serialization.descriptors.buildClassSerialDescriptor
import kotlinx.serialization.descriptors.nullable
import kotlinx.serialization.encoding.Decoder
import kotlinx.serialization.encoding.Encoder
import kotlinx.serialization.json.Json
import kotlinx.serialization.json.JsonDecoder
import kotlinx.serialization.json.JsonElement
import kotlinx.serialization.json.JsonEncoder
import kotlinx.serialization.json.JsonNull
import kotlinx.serialization.json.JsonObject
import kotlinx.serialization.json.JsonPrimitive
import kotlinx.serialization.json.JsonUnquotedLiteral
import kotlinx.serialization.json.jsonObject
import kotlinx.serialization.json.jsonPrimitive

// RuntimeJson 与 Go encoding/json 对齐：非 omit 的空值写 null，omit 字段为空时省略，忽略未知字段。
val RuntimeJson: Json = Json {
    encodeDefaults = true
    explicitNulls = true
    ignoreUnknownKeys = true
}

class RPCMethod<P, R>(val name: String, val params: KSerializer<P>, val reply: KSerializer<R>)

// ULongAsJsonNumberSerializer 按 JSON 数字原文读写无符号整数，不经过 Double 或 Long。
object ULongAsJsonNumberSerializer : KSerializer<ULong> {
    override val descriptor: SerialDescriptor =
        PrimitiveSerialDescriptor("cat.vaala.openvaala.protocol.ULongAsJsonNumber", PrimitiveKind.LONG)

    override fun deserialize(decoder: Decoder): ULong {
        val value = (decoder as JsonDecoder).decodeJsonElement() as? JsonPrimitive
        if (value == null || value.isString) throw SerializationException("expected an unsigned JSON number")
        return value.content.toULongOrNull() ?: throw SerializationException("expected an unsigned JSON number")
    }

    override fun serialize(encoder: Encoder, value: ULong) {
        (encoder as JsonEncoder).encodeJsonElement(JsonUnquotedLiteral(value.toString()))
    }
}

// PresentJsonElementSerializer 让可选任意 JSON 区分缺键（Kotlin null）和显式 null（JsonNull）。
object PresentJsonElementSerializer : KSerializer<JsonElement?> {
    override val descriptor: SerialDescriptor = JsonElement.serializer().descriptor.nullable

    override fun deserialize(decoder: Decoder): JsonElement = (decoder as JsonDecoder).decodeJsonElement()

    override fun serialize(encoder: Encoder, value: JsonElement?) {
        if (value == null) encoder.encodeNull() else (encoder as JsonEncoder).encodeJsonElement(value)
    }
}

// Base64ByteArraySerializer 与 Go []byte 一致，使用带填充的标准 Base64。
object Base64ByteArraySerializer : KSerializer<ByteArray> {
    override val descriptor: SerialDescriptor =
        PrimitiveSerialDescriptor("cat.vaala.openvaala.protocol.Base64ByteArray", PrimitiveKind.STRING)

    override fun deserialize(decoder: Decoder): ByteArray = java.util.Base64.getDecoder().decode(decoder.decodeString())

    override fun serialize(encoder: Encoder, value: ByteArray) {
        encoder.encodeString(java.util.Base64.getEncoder().encodeToString(value))
    }
}

`

// kotlinTypeAnnotation 返回命名类型在使用处需要的序列化器注解。
func kotlinTypeAnnotation(typ reflect.Type) string {
	switch typ.Kind() {
	case reflect.Uint, reflect.Uint8, reflect.Uint16, reflect.Uint32, reflect.Uint64:
		return kotlinULongAnnotation
	case reflect.Slice:
		if typ.Elem() == reflect.TypeFor[byte]() {
			return kotlinBase64Annotation
		}
	}
	return ""
}

func kotlinNullable(name string, nullable bool) string {
	if nullable {
		return name + "?"
	}
	return name
}

func kotlinNullableSerializer(serializer string, nullable bool) string {
	if nullable {
		return serializer + ".nullable"
	}
	return serializer
}

// kotlinConstantName 把线上值转成 Kotlin 类或常量名，例如 turn_interrupted 转成 TurnInterrupted。
func kotlinConstantName(value string) string {
	if value == "" {
		return "Empty"
	}
	return upperFirst(caseName(value))
}

func kotlinIdentifier(name string) string {
	switch name {
	case "as", "break", "class", "continue", "do", "else", "false", "for", "fun", "if", "in", "interface", "is", "null", "object", "package", "return", "super", "this", "throw", "true", "try", "typealias", "typeof", "val", "var", "when", "while":
		return "`" + name + "`"
	default:
		return name
	}
}

func kotlinString(value string) string {
	// 1. 转义引号、反斜杠、模板符号和控制字符。
	var source strings.Builder
	source.WriteByte('"')
	for _, character := range value {
		switch character {
		case '"', '\\', '$':
			source.WriteByte('\\')
			source.WriteRune(character)
		default:
			if character < 0x20 || character == 0x7f {
				source.WriteString(fmt.Sprintf("\\u%04x", character))
			} else {
				source.WriteRune(character)
			}
		}
	}
	source.WriteByte('"')
	return source.String()
}
