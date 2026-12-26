package lua

import (
	"fmt"
	"reflect"
	"strings"

	glua "github.com/yuin/gopher-lua"
	"github.com/yuin/gopher-lua/ast"
	"github.com/yuin/gopher-lua/parse"
)

// compile turns source code into a function. Some code means something else to
// the interpreter than it says:
//
//   - `a, b = b, a` makes local variables the same.
//   - `a = f() and b` leaves a local variable alone if f returns false.
//   - f().x in the head of a for loop raises an error.
//   - A loop or goto that goes back to code that starts with a jump, such as
//     `if false then`, continues somewhere else.
//   - A goto separates the variables of its function from the closures that
//     use them.
//
// All of this works where local variables are declared, so that's what such
// code becomes first. See the issues 440, 540 and 564 as well as the pull
// request 569 of https://github.com/yuin/gopher-lua.
func compile(L *glua.LState, source, name string) (*glua.LFunction, error) {
	var proto *glua.FunctionProto
	chunk, err := parse.Parse(strings.NewReader(source), name)
	if err == nil {
		declareTemporaries(reflect.ValueOf(&chunk))
		proto, err = glua.Compile(chunk, name)
	}
	if err != nil {
		return nil, &glua.ApiError{Type: glua.ApiErrorSyntax, Object: glua.LString(err.Error()), Cause: err}
	}
	return L.NewFunctionFromProto(proto), nil
}

// loaders are the other functions of Lua's library that load code, in terms
// of loadstring.
const loaders = `
	local loadstring, find = loadstring, package.loaders[2]
	function loadfile(path)
		local file, err = io.open(path, "rb")
		if not file then return nil, err end
		local source = file:read("*a"):gsub("^#[^\n]*", "")
		file:close()
		return loadstring(source, path)
	end
	local loadfile = loadfile
	function dofile(path) return assert(loadfile(path))() end
	function load(read, name)
		local parts = {}
		for part in read do
			if type(part) ~= "string" then return nil, "reader function must return a string" end
			if part == "" then break end
			table.insert(parts, part)
		end
		return loadstring(table.concat(parts), name or "=(load)")
	end
	package.loaders[2] = function(name)
		local module = find(name)
		if type(module) ~= "function" then return module end
		return assert(loadfile(debug.getinfo(module, "S").source))
	end`

// adaptLoaders has all functions of Lua's library that load code use compile.
func adaptLoaders(L *glua.LState) {
	L.SetGlobal("loadstring", L.NewFunction(func(L *glua.LState) int {
		fn, err := compile(L, L.CheckString(1), L.OptString(2, "<string>"))
		if err != nil {
			L.Push(glua.LNil)
			L.Push(glua.LString(err.Error()))
			return 2
		}
		L.Push(fn)
		return 1
	}))
	if err := L.DoString(loaders); err != nil {
		panic(err)
	}
}

// landing is a statement that does nothing, for a jump to lead to.
var landing ast.Stmt = &ast.DoBlockStmt{Stmts: []ast.Stmt{&ast.LocalAssignStmt{Names: []string{"(landing)"}}}}

// declareTemporaries changes all statements in a part of the syntax tree as
// [compile] says.
func declareTemporaries(node reflect.Value) {
	switch node.Kind() {
	case reflect.Interface, reflect.Pointer:
		if !node.IsNil() {
			declareTemporaries(node.Elem())
		}
	case reflect.Struct:
		for i := range node.NumField() {
			declareTemporaries(node.Field(i))
		}
	case reflect.Slice:
		for i := range node.Len() {
			declareTemporaries(node.Index(i))
		}
		stmts, ok := node.Interface().([]ast.Stmt)
		if !ok {
			return
		}
		var changed []ast.Stmt
		target := true // whether what comes next is where a jump may lead
		for _, stmt := range stmts {
			_, label := stmt.(*ast.LabelStmt)
			if target && !label {
				changed = append(changed, landing)
			}
			changed = append(changed, viaLocals(stmt))
			target = label
		}
		node.Set(reflect.ValueOf(changed))
	}
}

// viaLocals returns a statement that does the same as stmt, with the values
// in local variables of their own if that is needed, see compile.
func viaLocals(stmt ast.Stmt) ast.Stmt {
	block := &ast.DoBlockStmt{}
	place := func(node ast.PositionHolder) {
		node.SetLine(stmt.Line())
		node.SetLastLine(stmt.LastLine())
	}
	// locals declares n variables with the given values, and returns them.
	// No name in a program looks like theirs.
	locals := func(n int, values ...ast.Expr) []ast.Expr {
		declaration := &ast.LocalAssignStmt{Exprs: values}
		place(declaration)
		variables := make([]ast.Expr, n)
		for i := range variables {
			variable := &ast.IdentExpr{Value: fmt.Sprintf("(%d.%d)", len(block.Stmts), i)}
			place(variable)
			declaration.Names = append(declaration.Names, variable.Value)
			variables[i] = variable
		}
		block.Stmts = append(block.Stmts, declaration)
		return variables
	}

	switch s := stmt.(type) {
	case *ast.AssignStmt:
		if len(s.Lhs) == 1 {
			_, toVariable := s.Lhs[0].(*ast.IdentExpr)
			if _, ok := s.Rhs[0].(*ast.LogicalOpExpr); !ok || !toVariable {
				return stmt
			}
		}
		targets := make([]ast.Expr, len(s.Lhs))
		for i, target := range s.Lhs {
			targets[i] = target
			if field, ok := target.(*ast.AttrGetExpr); ok {
				parts := locals(2, field.Object, field.Key)
				field = &ast.AttrGetExpr{Object: parts[0], Key: parts[1]}
				place(field)
				targets[i] = field
			}
		}
		values := locals(len(targets), s.Rhs...)
		// From the last to the first, as Lua does.
		for i := len(targets) - 1; i >= 0; i-- {
			assignment := &ast.AssignStmt{Lhs: targets[i : i+1], Rhs: values[i : i+1]}
			place(assignment)
			block.Stmts = append(block.Stmts, assignment)
		}
	case *ast.GenericForStmt:
		s.Exprs = locals(3, s.Exprs...)
		block.Stmts = append(block.Stmts, s)
	case *ast.GotoStmt:
		// Only if a goto leaves a block with a variable that a closure uses,
		// it separates no more than that. This one never comes into being.
		variable := locals(1)[0]
		closure := &ast.FunctionExpr{ParList: &ast.ParList{}, Stmts: []ast.Stmt{&ast.ReturnStmt{Exprs: []ast.Expr{variable}}}}
		locals(1, &ast.LogicalOpExpr{Operator: "and", Lhs: variable, Rhs: closure})
		block.Stmts = append(block.Stmts, s)
	default:
		return stmt
	}
	place(block)
	return block
}
