package sqlite

import (
	"encoding/json"
	"fmt"
	"strings"

	"github.com/VaalaCat/openvaala/pkg/storage"
)

// getRecordFieldPaths 检查记录分组声明并生成各字段的 SQL JSON 路径。
func getRecordFieldPaths(namespaces []storage.RecordNamespace) (map[string]map[string]string, error) {
	// 1. 检查分组名称和重复声明。
	paths := make(map[string]map[string]string, len(namespaces))
	for _, namespace := range namespaces {
		if !namespacePattern.MatchString(namespace.Name) {
			return nil, fmt.Errorf("invalid record namespace %q", namespace.Name)
		}
		if _, found := paths[namespace.Name]; found {
			return nil, fmt.Errorf("duplicate record namespace %q", namespace.Name)
		}
		// 2. 检查字段名称和路径，逐段编码 JSON 键。
		fields := make(map[string]string, len(namespace.Fields))
		for _, field := range namespace.Fields {
			if field.Name == "" || len(field.PayloadJSONPath) == 0 {
				return nil, fmt.Errorf("record namespace %q field requires a name and payload JSON path", namespace.Name)
			}
			if _, found := fields[field.Name]; found {
				return nil, fmt.Errorf("duplicate record field %q in namespace %q", field.Name, namespace.Name)
			}
			path := "$"
			for _, key := range field.PayloadJSONPath {
				encoded, _ := json.Marshal(key)
				path += "." + string(encoded)
			}
			fields[field.Name] = path
		}
		// 3. 要求索引字段已在分组中声明。
		for _, field := range namespace.IndexedFields {
			if _, found := fields[field]; !found {
				return nil, fmt.Errorf("unknown indexed field %q in namespace %q", field, namespace.Name)
			}
		}
		paths[namespace.Name] = fields
	}
	return paths, nil
}

// quoteIdentifier 返回加双引号的 SQL 名称。
func quoteIdentifier(value string) string {
	// 1. 将名称内部的双引号写成两个双引号，再包上双引号。
	return `"` + strings.ReplaceAll(value, `"`, `""`) + `"`
}

// getRecordFilterSQL 将记录筛选条件转换为 SQL 表达式和参数。
func getRecordFilterSQL(fieldPaths map[string]string, filter storage.RecordFilter) (string, []any, error) {
	// 1. 空条件返回空表达式，按 Logic 选择 AND 或 OR。
	if len(filter.Conditions) == 0 {
		return "", nil, nil
	}
	separator := " AND "
	switch filter.Logic {
	case "", storage.RecordFilterAnd:
	case storage.RecordFilterOr:
		separator = " OR "
	default:
		return "", nil, fmt.Errorf("unsupported filter logic %q", filter.Logic)
	}
	// 2. 检查字段和操作符，等值比较将缺失字段按空串处理。
	conditions := make([]string, 0, len(filter.Conditions))
	var arguments []any
	for _, condition := range filter.Conditions {
		path, found := fieldPaths[condition.Field]
		if !found {
			return "", nil, fmt.Errorf("unknown filter field %q", condition.Field)
		}
		if condition.Operator == storage.RecordFilterOperatorEqual || condition.Operator == storage.RecordFilterOperatorNotEqual {
			if len(condition.Values) != 1 {
				return "", nil, fmt.Errorf("filter %q requires exactly one value", condition.Field)
			}
			operator := " = "
			if condition.Operator == storage.RecordFilterOperatorNotEqual {
				operator = " != "
			}
			conditions = append(conditions, "(COALESCE(CAST(json_extract(payload, ?) AS TEXT), '')"+operator+"?)")
			arguments = append(arguments, path, condition.Values[0])
			continue
		}
		path = quoteRecordFieldPath(path)
		expression := "json_extract(CAST(payload AS TEXT), " + path + ")"
		var comparison string
		switch condition.Operator {
		case storage.RecordFilterIn, storage.RecordFilterNotIn:
			if len(condition.Values) == 0 {
				return "", nil, fmt.Errorf("filter %q requires at least one value", condition.Field)
			}
			placeholders := strings.TrimSuffix(strings.Repeat("?,", len(condition.Values)), ",")
			op := " IN "
			if condition.Operator == storage.RecordFilterNotIn {
				op = " NOT IN "
			}
			comparison = expression + op + "(" + placeholders + ")"
		case storage.RecordFilterContains:
			if len(condition.Values) != 1 {
				return "", nil, fmt.Errorf("filter %q requires exactly one value", condition.Field)
			}
			comparison = "instr(" + expression + ", ?) > 0"
		default:
			return "", nil, fmt.Errorf("unsupported filter operator %q", condition.Operator)
		}
		conditions = append(conditions, "(json_type(CAST(payload AS TEXT), "+path+") = 'text' AND "+comparison+")")
		for _, value := range condition.Values {
			arguments = append(arguments, value)
		}
	}
	// 3. 用选定的连接符组合条件并添加外层括号。
	return "(" + strings.Join(conditions, separator) + ")", arguments, nil
}

// quoteRecordFieldPath 将 JSON 路径写为 SQL 字符串常量，使查询和索引使用相同表达式。
func quoteRecordFieldPath(path string) string {
	return "'" + strings.ReplaceAll(path, "'", "''") + "'"
}
