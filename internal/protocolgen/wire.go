package main

import (
	"encoding"
	"encoding/json"
	"fmt"
	"go/constant"
	"go/types"
	"maps"
	"reflect"
	"slices"
	"strings"
	"time"

	"github.com/VaalaCat/openvaala/pkg/dao"
	"github.com/VaalaCat/openvaala/pkg/runtimeprotocol"
	"golang.org/x/tools/go/packages"
)

// wireProtocol 保存从协议表发现的线上命名类型和与语言无关的声明名。
type wireProtocol struct {
	types map[reflect.Type]string
	names map[string]reflect.Type
}

// wireField 是结构体按 Go JSON 规则展开后的一个线上字段。
type wireField struct {
	name, key               string
	typ                     reflect.Type
	optional, omit, pointer bool
}

// discoverWireProtocol 从方法、通知和 JSON-RPC 帧出发登记所有可达的命名类型。
func discoverWireProtocol() (*wireProtocol, error) {
	// 1. 登记方法参数和结果。
	p := &wireProtocol{types: make(map[reflect.Type]string), names: make(map[string]reflect.Type)}
	for _, method := range runtimeprotocol.Methods {
		if err := p.register(method.Params); err != nil {
			return nil, fmt.Errorf("%s params: %w", method.Name, err)
		}
		if err := p.register(method.Result); err != nil {
			return nil, fmt.Errorf("%s result: %w", method.Name, err)
		}
	}

	// 2. 登记双向通知参数和线上帧。
	for _, notification := range slices.Concat(runtimeprotocol.ServerNotifications, runtimeprotocol.ClientNotifications) {
		if err := p.register(notification.Params); err != nil {
			return nil, fmt.Errorf("notification %s params: %w", notification.Name, err)
		}
	}
	for _, frame := range []reflect.Type{reflect.TypeFor[runtimeprotocol.JSONRPCRequest](), reflect.TypeFor[runtimeprotocol.JSONRPCMessage]()} {
		if err := p.register(frame); err != nil {
			return nil, err
		}
	}
	return p, nil
}

// register 登记命名类型，再递归登记其字段或容器元素。
func (p *wireProtocol) register(typ reflect.Type) error {
	// 1. 跳过专用 JSON 编码，展开指针和未命名类型。
	typ = resolveWireType(typ)
	switch {
	case typ == reflect.TypeFor[json.RawMessage]() || typ == reflect.TypeFor[time.Time]():
		return nil
	case typ.Kind() == reflect.Pointer:
		return p.register(typ.Elem())
	case typ.Name() == "" || typ.PkgPath() == "":
		return p.registerUnderlying(typ)
	}
	if reflect.PointerTo(typ).Implements(reflect.TypeFor[json.Marshaler]()) ||
		reflect.PointerTo(typ).Implements(reflect.TypeFor[encoding.TextMarshaler]()) {
		return fmt.Errorf("%s has a custom JSON encoding", typ)
	}

	// 2. 以 Go 名字登记；泛型游标按类型实参拼出具体名字。
	if _, ok := p.types[typ]; ok {
		return nil
	}
	name := typ.Name()
	if base, arguments, ok := strings.Cut(name, "["); ok {
		name = base
		for _, argument := range strings.Split(strings.TrimSuffix(arguments, "]"), ",") {
			name += upperFirst(argument[strings.LastIndexByte(argument, '.')+1:])
		}
	}
	if other, ok := p.names[name]; ok {
		return fmt.Errorf("wire type %s names both %s and %s", name, other, typ)
	}
	p.types[typ], p.names[name] = name, typ
	if typ.Kind() == reflect.Struct {
		_, err := p.getFields(typ)
		return err
	}
	return p.registerUnderlying(typ)
}

// registerUnderlying 校验标量并递归登记容器元素。
func (p *wireProtocol) registerUnderlying(typ reflect.Type) error {
	switch typ.Kind() {
	case reflect.Bool, reflect.String, reflect.Interface,
		reflect.Int, reflect.Int8, reflect.Int16, reflect.Int32, reflect.Int64,
		reflect.Uint, reflect.Uint8, reflect.Uint16, reflect.Uint32, reflect.Uint64,
		reflect.Float32, reflect.Float64:
		return nil
	case reflect.Slice, reflect.Array:
		return p.register(typ.Elem())
	case reflect.Map:
		if typ.Key().Kind() != reflect.String {
			return fmt.Errorf("unsupported JSON map key: %s", typ.Key())
		}
		return p.register(typ.Elem())
	}
	return fmt.Errorf("unsupported wire type: %s", typ)
}

// getFields 按 JSON 标签展开匿名字段，选择同名线上字段并登记其类型。
func (p *wireProtocol) getFields(typ reflect.Type) ([]wireField, error) {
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
	fields := make([]wireField, 0, len(selected))
	for index, field := range candidates {
		if selected[field.key] != index || ambiguous[field.key] {
			continue
		}
		if err := p.register(field.field.Type); err != nil {
			return nil, fmt.Errorf("%s.%s: %w", typ, field.field.Name, err)
		}
		fields = append(fields, wireField{
			name: lowerFirst(field.field.Name), key: field.key, typ: field.field.Type,
			optional: isWireNullable(field.field.Type) || field.omit, omit: field.omit,
			pointer: field.field.Type.Kind() == reflect.Pointer,
		})
	}
	return fields, nil
}

// getStringEnums 从可达包的作用域收集命名字符串类型的常量值。
func (p *wireProtocol) getStringEnums() (map[reflect.Type][]string, error) {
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
		return nil, fmt.Errorf("load string enums: %w", err)
	}

	// 2. 按类型记录常量值，合并值相同的常量。
	enums := make(map[reflect.Type][]string)
	for _, pkg := range loaded {
		if len(pkg.Errors) > 0 {
			return nil, fmt.Errorf("load string enums from %s: %w", pkg.PkgPath, pkg.Errors[0])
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

// resolveWireType 把与协议同形的存储类型换成协议声明。
func resolveWireType(typ reflect.Type) reflect.Type {
	if typ == reflect.TypeFor[dao.LoggedItem]() {
		return reflect.TypeFor[runtimeprotocol.LoggedItem]()
	}
	return typ
}

// isWireNullable 判断 Go 值是否可能在线上编码成 null。
func isWireNullable(typ reflect.Type) bool {
	if typ == reflect.TypeFor[json.RawMessage]() {
		return false
	}
	return typ.Kind() == reflect.Pointer || typ.Kind() == reflect.Slice || typ.Kind() == reflect.Map
}

func lowerFirst(name string) string {
	end := 0
	for end < len(name) && name[end] >= 'A' && name[end] <= 'Z' {
		end++
	}
	if end > 1 && end < len(name) && name[end] >= 'a' && name[end] <= 'z' {
		end--
	}
	return strings.ToLower(name[:end]) + name[end:]
}

func upperFirst(name string) string {
	return strings.ToUpper(name[:1]) + name[1:]
}

func caseName(name string) string {
	parts := strings.FieldsFunc(name, func(character rune) bool {
		return character == '/' || character == '_' || character == '-'
	})
	for index := 1; index < len(parts); index++ {
		parts[index] = upperFirst(parts[index])
	}
	return lowerFirst(strings.Join(parts, ""))
}
