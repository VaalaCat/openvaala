package main

import (
	"os"
	"strings"
	"testing"

	"github.com/VaalaCat/openvaala/pkg/runtimeprotocol"
)

const kotlinProtocolPath = "../../android/runtime-protocol/src/main/kotlin/cat/vaala/openvaala/protocol/RuntimeProtocol.generated.kt"

// TestGeneratedKotlinProtocolUpToDate 核对仓库里生成的 Kotlin 源码及 Go 协议表的条目数。
func TestGeneratedKotlinProtocolUpToDate(t *testing.T) {
	// 1. 核对 Kotlin 文件与当前 Go 类型生成的结果。
	source, err := generateKotlinProtocol()
	if err != nil {
		t.Fatal(err)
	}
	generated, err := os.ReadFile(kotlinProtocolPath)
	if err != nil {
		t.Fatal(err)
	}
	if string(generated) != source {
		t.Fatal("RuntimeProtocol.generated.kt is stale; run go run ./internal/protocolgen -lang kotlin android/runtime-protocol/src/main/kotlin/cat/vaala/openvaala/protocol/RuntimeProtocol.generated.kt")
	}

	// 2. 核对方法表和两张通知表的条目数（通知不含 Unknown）。
	cases := []struct {
		name, declaration, member string
		count                     int
	}{
		{"methods", "object RuntimeMethods {\n", " = RPCMethod(", len(runtimeprotocol.Methods)},
		{"server notifications", "sealed interface ServerNotification {\n", "    data class ", len(runtimeprotocol.ServerNotifications) + 1},
		{"client notifications", "sealed interface ClientNotification {\n", "    data class ", len(runtimeprotocol.ClientNotifications) + 1},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			_, declaration, _ := strings.Cut(source, tc.declaration)
			body, _, _ := strings.Cut(declaration, "\n}\n")
			if count := strings.Count(body, tc.member); count != tc.count {
				t.Errorf("generated %d entries, want %d", count, tc.count)
			}
		})
	}
}

// TestKotlinProtocolDeclarations 检查 Kotlin 映射规则落到生成结果里的关键声明。
func TestKotlinProtocolDeclarations(t *testing.T) {
	source, err := generateKotlinProtocol()
	if err != nil {
		t.Fatal(err)
	}
	cases := []struct{ name, want string }{
		{"header", "// 由 internal/protocolgen 生成，不要手改"},
		{"opt_in", "@file:OptIn(ExperimentalSerializationApi::class)\n\npackage cat.vaala.openvaala.protocol\n"},
		{"protocol_version", `const val runtimeProtocolVersion = "6"`},
		{"json_config", "val RuntimeJson: Json = Json {\n    encodeDefaults = true\n    explicitNulls = true\n    ignoreUnknownKeys = true\n}"},
		{"rpc_method", "class RPCMethod<P, R>(val name: String, val params: KSerializer<P>, val reply: KSerializer<R>)"},
		{"method_create", `val conversationCreate = RPCMethod("conversation/create", CreateConversationParams.serializer(), ConversationResult.serializer())`},
		{"method_nullable_slice_reply", `val skillList = RPCMethod("skill/list", ListSkillsParams.serializer(), ListSerializer(SkillInfo.serializer()).nullable)`},
		{"unsigned_alias_use", `@SerialName("next_cursor") @EncodeDefault(EncodeDefault.Mode.NEVER) val nextCursor: @Serializable(with = ULongAsJsonNumberSerializer::class) Ordinal? = null,`},
		{"unsigned_alias", "typealias Ordinal = ULong"},
		{"present_json", `@SerialName("content") @EncodeDefault(EncodeDefault.Mode.NEVER) val content: @Serializable(with = PresentJsonElementSerializer::class) JsonElement? = null,`},
		{"bytes_base64", "@Serializable(with = Base64ByteArraySerializer::class) ByteArray"},
		{"string_alias", "typealias ConversationID = String"},
		{"string_enum", "@Serializable\n@JvmInline\nvalue class ItemKind(val rawValue: String) {"},
		{"string_enum_value", `        val TurnInterrupted = ItemKind("turn_interrupted")`},
		{"empty_struct", "@Serializable\ndata object EmptyParams\n"},
		{"item_union", "@Serializable(with = Item.Serializer::class)\nsealed interface Item {"},
		{"item_payload", "data class Message(override val metadata: Metadata, val payload: cat.vaala.openvaala.protocol.Message?) : Item {"},
		{"item_without_payload", "data class TurnInterrupted(override val metadata: Metadata) : Item {"},
		{"item_unknown", "data class Unknown(val rawKind: String, val fields: JsonObject) : Item {"},
		{"item_metadata", "    @Serializable\n    data class Metadata(\n"},
		{"item_metadata_qualified", "val modelCallResult: cat.vaala.openvaala.protocol.ModelCallResult? = null,"},
		{"content_without_metadata", "data class Text(val payload: cat.vaala.openvaala.protocol.TextContent?) : Content {"},
		{"server_notification", "data class ItemDelta(val params: cat.vaala.openvaala.protocol.ItemEventParams) : ServerNotification {"},
		{"server_notification_unknown", "data class Unknown(override val method: String, val params: JsonElement?) : ServerNotification"},
		{"client_notification_unknown", "data class Unknown(override val method: String, val params: JsonElement?) : ClientNotification"},
		{"non_omit_nullable", `@SerialName("items") val items: List<LoggedItem>? = null,`},
		{"pointer_list_element", "List<ImageContent?>?"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if !strings.Contains(source, tc.want) {
				t.Errorf("generated Kotlin does not contain %q", tc.want)
			}
		})
	}
}
