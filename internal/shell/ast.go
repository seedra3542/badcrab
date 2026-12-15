package shell

// ---- statements

type Stmt interface{}

type Block struct {
	Stmts  []Stmt
	Src    string
	Params []Param
	Scope  *Scope // captured when the block literal is evaluated
}

type Param struct {
	Name    string
	Default Expr
}

type Pipeline struct {
	Cmds []*Command
	Bg   bool
	Not  bool
	Src  string
}

type Command struct {
	Words  []*Word
	Expr   Expr // expression stage when non-nil
	Redirs []*Redirect
}

type Redirect struct {
	Fd     int    // 0,1,2 ; -1 = both stdout+stderr
	Op     string // ">", ">>", "<", "<<", "dup"
	Target *Word
	Dup    int
	Here   *Word // heredoc body (interpolated or literal)
}

type AndOr struct {
	L, R Stmt
	Op   string // "&&" or "||"
}

type Assign struct {
	Target Expr // *VarExpr, *IndexExpr, *PropExpr
	Op     string
	Value  Expr // may be nil for ++/--
}

type ExprStmt struct{ E Expr }

type Cond struct {
	E Expr // value condition (PowerShell style)
	S Stmt // exit-status condition (bash style)
}

type IfStmt struct {
	Conds  []*Cond
	Blocks []*Block
	Else   *Block
}

type WhileStmt struct {
	Cond  *Cond
	Body  *Block
	Until bool
}

type ForStmt struct {
	Init Stmt
	Cond Expr
	Step Stmt
	Body *Block
}

type ForeachStmt struct {
	Var  string
	Iter Expr
	Body *Block
}

type FuncDef struct {
	Name string
	Body *Block
}

type TryStmt struct {
	Body    *Block
	Catch   *Block
	Finally *Block
}

type SwitchStmt struct {
	Subject Expr
	Cases   []*SwitchCase
	Default *Block
}

type SwitchCase struct {
	Match Expr
	Body  *Block
}

type ReturnStmt struct{ E Expr }
type BreakStmt struct{}
type ContinueStmt struct{}
type ThrowStmt struct{ E Expr }

// ---- words

type Word struct {
	Parts []*WPart
}

type WPart struct {
	Lit    string
	E      Expr
	Quoted bool
	Glob   bool
	Tilde  bool
}

// ---- expressions

type Expr interface{}

type LitExpr struct{ V any }
type InterpExpr struct{ Parts []*WPart }
type VarExpr struct{ Name string }
type SubExpr struct {
	Stmts []Stmt
	Array bool
}
type ArrayExpr struct{ Elems []Expr }
type HashExpr struct{ Keys, Vals []Expr }
type BlockExpr struct{ B *Block }
type BinExpr struct {
	Op   string
	L, R Expr
}
type UnExpr struct {
	Op string
	X  Expr
}
type PropExpr struct {
	X        Expr
	Name     string
	Fallback bool // unquoted-word access: if missing, keep literal ".name"
}
type IndexExpr struct{ X, I Expr }
type CallExpr struct {
	X    Expr // *PropExpr
	Args []Expr
}
type CastExpr struct {
	Type string
	X    Expr
}
type WordExpr struct{ W *Word }
type IncExpr struct {
	Target Expr
	Delta  int64
}

// ArithExpr is bash-style $(( ... )): integer arithmetic with bare variable names.
type ArithExpr struct{ E Expr }

// ParamStmt is a script-level param(...) declaration.
type ParamStmt struct{ Params []Param }
