package main

import (
	"go/ast"
	"go/parser"
	"go/token"
	"strings"
	"testing"
)

var personalDataNames = map[string]bool{
	"content":      true,
	"sender":       true,
	"filename":     true,
	"name":         true,
	"existingName": true,
	"message":      true,
	"resp":         true,
	"chatJID":      true,
	"absPath":      true,
	"Message":      true,
	"MediaPath":    true,
	"Recipient":    true,
}

var infoLogCalls = map[string]bool{
	"logger.Infof": true,
	"slog.Info":    true,
}

func TestInfoLogsCarryNoMessageData(t *testing.T) {
	fileSet := token.NewFileSet()
	parsed, err := parser.ParseFile(fileSet, "main.go", nil, 0)
	if err != nil {
		t.Fatalf("parse main.go: %v", err)
	}
	ast.Inspect(parsed, func(node ast.Node) bool {
		call, ok := node.(*ast.CallExpr)
		if !ok {
			return true
		}
		selector, ok := call.Fun.(*ast.SelectorExpr)
		if !ok {
			return true
		}
		receiver, ok := selector.X.(*ast.Ident)
		if !ok || !infoLogCalls[receiver.Name+"."+selector.Sel.Name] {
			return true
		}
		for _, argument := range call.Args {
			if name := loggedValueName(argument); personalDataNames[name] {
				t.Errorf("%s: %s.%s logs %q at info level",
					fileSet.Position(call.Pos()), receiver.Name, selector.Sel.Name, name)
			}
			if literal, ok := argument.(*ast.BasicLit); ok && strings.Contains(literal.Value, "Message content") {
				t.Errorf("%s: logs message content at info level", fileSet.Position(call.Pos()))
			}
		}
		return true
	})
}

func loggedValueName(argument ast.Expr) string {
	switch value := argument.(type) {
	case *ast.Ident:
		return value.Name
	case *ast.SelectorExpr:
		return value.Sel.Name
	}
	return ""
}
