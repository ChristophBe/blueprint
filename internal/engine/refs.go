package engine

import (
	"text/template"
	"text/template/parse"
)

// dataRefs says which structured data a parsed template can reach, so render
// copies only that (copying is O(size of the data)). The analysis is
// conservative: whenever the template could reach data in a way that is not a
// plain field path (a bare dot, $, .vars or .steps passed on or stored in a
// variable, a chain, a template call), everything is copied.
type dataRefs struct {
	allVars  bool
	vars     map[string]bool // names read as .vars.<name>
	allJSON  bool
	jsonStep map[string]bool // ids read as .steps.<id>.json
}

// templateRefs walks every template of t, including define blocks.
func templateRefs(t *template.Template) dataRefs {
	r := dataRefs{vars: map[string]bool{}, jsonStep: map[string]bool{}}
	for _, tt := range t.Templates() {
		if tt.Tree != nil && tt.Root != nil {
			r.walk(tt.Root)
		}
	}
	return r
}

func (r *dataRefs) all() { r.allVars, r.allJSON = true, true }

// field records a field path that starts at the data root (.vars.x, .steps.x.json).
func (r *dataRefs) field(ident []string) {
	if len(ident) == 0 {
		r.all()
		return
	}
	switch ident[0] {
	case "vars":
		if len(ident) == 1 {
			r.allVars = true
		} else {
			r.vars[ident[1]] = true
		}
	case "steps":
		switch {
		case len(ident) < 3:
			r.allJSON = true
		case ident[2] == "json":
			r.jsonStep[ident[1]] = true
		}
	}
}

func (r *dataRefs) walk(n parse.Node) {
	switch n := n.(type) {
	case *parse.ListNode:
		if n == nil {
			return
		}
		for _, c := range n.Nodes {
			r.walk(c)
		}
	case *parse.ActionNode:
		r.walk(n.Pipe)
	case *parse.PipeNode:
		if n == nil {
			return
		}
		for _, c := range n.Cmds {
			r.walk(c)
		}
	case *parse.CommandNode:
		for _, a := range n.Args {
			r.walk(a)
		}
	case *parse.IfNode:
		r.branch(&n.BranchNode)
	case *parse.RangeNode:
		r.branch(&n.BranchNode)
	case *parse.WithNode:
		r.branch(&n.BranchNode)
	case *parse.TemplateNode:
		r.walk(n.Pipe)
	case *parse.FieldNode:
		r.field(n.Ident)
	case *parse.VariableNode:
		// $ is the data root; other variables ($s := .steps) were assigned from
		// a pipe that is analysed where it is written.
		if n.Ident[0] == "$" {
			r.field(n.Ident[1:])
		}
	case *parse.DotNode, *parse.ChainNode:
		// the data may be reached through the dot or a parenthesised value
		r.all()
	}
}

func (r *dataRefs) branch(b *parse.BranchNode) {
	r.walk(b.Pipe)
	r.walk(b.List)
	r.walk(b.ElseList)
}
