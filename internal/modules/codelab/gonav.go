package codelab

import (
	"context"
	"errors"
	"go/ast"
	"go/build"
	"go/importer"
	"go/parser"
	"go/token"
	"go/types"
	"os"
	"path"
	"path/filepath"
	"sort"
	"strings"

	"dashbord/internal/store"
)

// goIndex answers navigation in Go code. Every identifier is resolved once by the type checker and
// only the result is kept: the syntax trees and type information of a large repository would take
// hundreds of megabytes. Dependencies that are not downloaded leave a few identifiers unresolved.
type goIndex struct {
	objs   []goObj
	files  []string
	byFile map[string][]goRef // sorted by position
	refs   map[int32][]goRef  // uses and definitions by object
	impls  map[int32][]int32  // interface → types implementing it, and the other way round; also per method
}

type goObj struct {
	name, kind, sig, doc string
	owner                string // type of a method
	def                  goRef  // file < 0: not in this repository
	url                  string
}

type goRef struct {
	file, line, col, end int32
	obj                  int32
	in                   int32 // enclosing function (object), -1 outside of functions
	kind                 byte  // d(efinition) c(all) r(eference)
}

func (o *goObj) full() string {
	if o.owner != "" {
		return o.owner + "." + o.name
	}
	return o.name
}

func (m *Module) goNavigator(rp *store.CodelabRepo) (navigator, error) {
	m.navMu.Lock() // one build at a time: concurrent requests for a file wait for the same index
	defer m.navMu.Unlock()
	key := rp.ID + "|" + rp.LocalDir + "|" + rp.Subdir + "|" + sourceFingerprint(rp.LocalDir, rp.Subdir)
	if m.goNav != nil && m.goNavKey == key {
		return m.goNav, nil
	}
	ix, err := buildGoIndex(rp.LocalDir, rp.Subdir)
	if err != nil {
		return nil, err
	}
	m.goNav, m.goNavKey = ix, key
	return ix, nil
}

func (ix *goIndex) at(file string, line, col int) (goRef, bool) {
	list := ix.byFile[file]
	i := sort.Search(len(list), func(i int) bool {
		return int(list[i].line) > line || int(list[i].line) == line && int(list[i].end) >= col
	})
	if i < len(list) && int(list[i].line) == line && int(list[i].col) <= col {
		return list[i], true
	}
	return goRef{}, false
}

func (ix *goIndex) loc(r goRef) navLoc {
	l := navLoc{File: ix.files[r.file], Line: int(r.line), Col: int(r.col), End: int(r.end)}
	l.Kind = map[byte]string{'d': "def", 'c': "call", 'r': "ref"}[r.kind]
	if r.in >= 0 && r.kind != 'd' {
		l.In = ix.objs[r.in].full()
	}
	return l
}

func (ix *goIndex) Info(_ context.Context, file string, line, col int) (*navInfo, error) {
	ref, ok := ix.at(file, line, col)
	if !ok {
		return &navInfo{}, nil
	}
	o := ix.objs[ref.obj]
	info := &navInfo{Found: true, Name: o.name, Kind: o.kind, Signature: o.sig, Doc: o.doc, URL: o.url}
	if o.def.file >= 0 {
		info.Defs = []navLoc{ix.loc(o.def)}
	} else {
		info.External = true
	}
	return info, nil
}

func (ix *goIndex) References(_ context.Context, file string, line, col int) (*navRefs, error) {
	ref, ok := ix.at(file, line, col)
	if !ok {
		return nil, errors.New("这个位置没有可以查询的符号")
	}
	res := &navRefs{}
	for _, r := range ix.refs[ref.obj] {
		res.Refs = append(res.Refs, ix.loc(r))
	}
	for _, id := range ix.impls[ref.obj] {
		if d := ix.objs[id].def; d.file >= 0 {
			l := ix.loc(d)
			l.In = ix.objs[id].full()
			res.Impls = append(res.Impls, l)
		}
	}
	return res, nil
}

func (ix *goIndex) Tokens(_ context.Context, file string) ([]navToken, error) {
	var out []navToken
	for _, r := range ix.byFile[file] {
		kind := ix.objs[r.obj].kind
		if kind == "method" {
			kind = "func"
		}
		out = append(out, navToken{Line: int(r.line), Col: int(r.col), Kind: kind})
	}
	return out, nil
}

// goUnit is the files of one package name in one directory.
type goUnit struct {
	path  string // import path
	base  []*ast.File
	extra []*ast.File // tests of the package and files for other platforms
}

type goBuilder struct {
	ix      *goIndex
	fset    *token.FileSet
	repoDir string
	fileIDs map[string]int32
	lines   map[int32][]string
	docs    map[token.Pos]string
	byPos   map[token.Pos]int32 // a definition is its position: re-checked packages share it
	byName  map[string]int32    // external symbols and packages
	pkgDefs map[string]*ast.File
}

func buildGoIndex(repoDir, subdir string) (*goIndex, error) {
	real, err := filepath.EvalSymlinks(repoDir)
	if err != nil {
		return nil, err
	}
	root := real
	if strings.TrimSpace(subdir) != "" {
		if root, _, err = resolveSafeRepoPath(real, subdir); err != nil {
			return nil, err
		}
	}
	b := &goBuilder{
		ix:      &goIndex{byFile: map[string][]goRef{}, refs: map[int32][]goRef{}, impls: map[int32][]int32{}},
		fset:    token.NewFileSet(),
		repoDir: real,
		fileIDs: map[string]int32{},
		lines:   map[int32][]string{},
		docs:    map[token.Pos]string{},
		byPos:   map[token.Pos]int32{},
		byName:  map[string]int32{},
		pkgDefs: map[string]*ast.File{},
	}
	units := b.parse(root)
	importable := map[string]*goUnit{}
	for _, u := range units {
		if len(u.base) == 0 {
			continue
		}
		if cur := importable[u.path]; cur == nil || len(u.base) > len(cur.base) {
			importable[u.path] = u
			b.pkgDefs[u.path] = u.base[0]
		}
	}

	std := importer.Default()
	checked := map[*goUnit]*types.Package{}
	running := map[*goUnit]bool{}
	var checkBase func(u *goUnit) *types.Package
	check := func(u *goUnit, files []*ast.File) (*types.Package, *types.Info) {
		info := &types.Info{
			Defs:      map[*ast.Ident]types.Object{},
			Uses:      map[*ast.Ident]types.Object{},
			Implicits: map[ast.Node]types.Object{},
		}
		conf := types.Config{
			FakeImportC: true,
			Error:       func(error) {}, // missing dependencies: keep what can be resolved
			Importer: importerFunc(func(p string) (*types.Package, error) {
				if dep := importable[p]; dep != nil {
					if tp := checkBase(dep); tp != nil {
						return tp, nil
					}
					return nil, errors.New("import cycle")
				}
				return std.Import(p)
			}),
		}
		tp, _ := conf.Check(u.path, b.fset, files, info)
		return tp, info
	}
	checkBase = func(u *goUnit) *types.Package {
		if tp, done := checked[u]; done || running[u] {
			return tp
		}
		running[u] = true
		tp, info := check(u, u.base)
		delete(running, u)
		checked[u] = tp
		for _, f := range u.base {
			b.collect(f, info)
		}
		return tp
	}
	for _, u := range units {
		if len(u.base) > 0 {
			checkBase(u)
		}
	}
	// Tests may import packages that import the package under test, so they are checked in a second
	// round against the finished packages.
	for _, u := range units {
		if len(u.extra) > 0 {
			_, info := check(u, append(append([]*ast.File{}, u.base...), u.extra...))
			for _, f := range u.extra {
				b.collect(f, info)
			}
		}
	}
	var pkgs []*types.Package
	for _, u := range units {
		if tp := checked[u]; tp != nil {
			pkgs = append(pkgs, tp)
		}
	}
	b.implementations(pkgs)
	for _, list := range b.ix.byFile {
		sort.Slice(list, func(i, j int) bool {
			if list[i].line != list[j].line {
				return list[i].line < list[j].line
			}
			return list[i].col < list[j].col
		})
	}
	return b.ix, nil
}

func (b *goBuilder) parse(root string) []*goUnit {
	units := map[string]*goUnit{}
	var order []string
	modules := map[string]string{}
	_ = filepath.WalkDir(root, func(full string, d os.DirEntry, err error) error {
		if err != nil {
			return nil
		}
		if d.IsDir() {
			if full != root && skipDir(d.Name()) {
				return filepath.SkipDir
			}
			return nil
		}
		if !d.Type().IsRegular() || !strings.HasSuffix(d.Name(), ".go") {
			return nil
		}
		src, err := os.ReadFile(full)
		if err != nil {
			return nil
		}
		f, _ := parser.ParseFile(b.fset, full, src, parser.ParseComments|parser.SkipObjectResolution)
		if f == nil || f.Name == nil {
			return nil
		}
		rel, _ := filepath.Rel(b.repoDir, full)
		rel = filepath.ToSlash(rel)
		id := int32(len(b.ix.files))
		b.ix.files = append(b.ix.files, rel)
		b.fileIDs[full] = id
		b.lines[id] = strings.Split(string(src), "\n")
		b.collectDocs(f)

		dir := filepath.Dir(full)
		key := dir + "|" + f.Name.Name
		u := units[key]
		if u == nil {
			u = &goUnit{path: b.importPath(dir, modules)}
			units[key] = u
			order = append(order, key)
		}
		match, merr := build.Default.MatchFile(dir, d.Name())
		if strings.HasSuffix(d.Name(), "_test.go") || merr == nil && !match {
			u.extra = append(u.extra, f)
		} else {
			u.base = append(u.base, f)
		}
		return nil
	})
	sort.Strings(order)
	out := make([]*goUnit, 0, len(order))
	for _, k := range order {
		out = append(out, units[k])
	}
	return out
}

// importPath follows the nearest go.mod: a repository may hold several modules.
func (b *goBuilder) importPath(dir string, modules map[string]string) string {
	for d := dir; ; d = filepath.Dir(d) {
		mod, seen := modules[d]
		if !seen {
			mod = readModulePath(d)
			modules[d] = mod
		}
		if mod != "" || d == b.repoDir || len(d) <= len(b.repoDir) {
			rel, _ := filepath.Rel(d, dir)
			return path.Join(mod, filepath.ToSlash(rel))
		}
	}
}

func (b *goBuilder) collectDocs(f *ast.File) {
	add := func(id *ast.Ident, groups ...*ast.CommentGroup) {
		for _, g := range groups {
			if t := strings.TrimSpace(g.Text()); t != "" {
				b.docs[id.Pos()] = truncateRunes(t, 1200)
				return
			}
		}
	}
	for _, decl := range f.Decls {
		switch d := decl.(type) {
		case *ast.FuncDecl:
			add(d.Name, d.Doc)
		case *ast.GenDecl:
			for _, spec := range d.Specs {
				switch s := spec.(type) {
				case *ast.TypeSpec:
					add(s.Name, s.Doc, d.Doc, s.Comment)
				case *ast.ValueSpec:
					for _, n := range s.Names {
						add(n, s.Doc, s.Comment, d.Doc)
					}
				}
			}
		}
	}
	ast.Inspect(f, func(n ast.Node) bool {
		if fl, ok := n.(*ast.Field); ok {
			for _, id := range fl.Names {
				add(id, fl.Doc, fl.Comment)
			}
		}
		return true
	})
}

// place converts a position in a parsed file; ok is false for anything outside of the repository.
func (b *goBuilder) place(pos token.Pos, name string) (goRef, bool) {
	if !pos.IsValid() {
		return goRef{}, false
	}
	p := b.fset.PositionFor(pos, false)
	id, ok := b.fileIDs[p.Filename]
	if !ok || p.Line > len(b.lines[id]) {
		return goRef{}, false
	}
	col := int32(utf16Col(b.lines[id][p.Line-1], p.Column-1))
	return goRef{file: id, line: int32(p.Line), col: col, end: col + int32(utf16Col(name, len(name))), in: -1, kind: 'd'}, true
}

func qualifier(p *types.Package) string { return p.Name() }

func objectKind(o types.Object) string {
	switch v := o.(type) {
	case *types.Func:
		if v.Signature().Recv() != nil {
			return "method"
		}
		return "func"
	case *types.Builtin:
		return "func"
	case *types.TypeName:
		return "type"
	case *types.Var:
		if v.IsField() {
			return "field"
		}
		return "var"
	case *types.PkgName:
		return "pkg"
	}
	return "const" // constants, nil
}

func signatureOf(o types.Object) string {
	if tn, ok := o.(*types.TypeName); ok && tn.Type() != nil && !tn.IsAlias() {
		// The full struct is what the definition shows; here only its form is useful.
		switch u := tn.Type().Underlying().(type) {
		case *types.Struct:
			return "type " + types.TypeString(tn.Type(), qualifier) + " struct"
		case *types.Interface:
			if u.NumMethods() > 0 {
				return "type " + types.TypeString(tn.Type(), qualifier) + " interface"
			}
		}
	}
	return truncateRunes(types.ObjectString(o, qualifier), 400)
}

// object returns the index entry of what an identifier stands for, or -1.
func (b *goBuilder) object(o types.Object) int32 {
	if o == nil {
		return -1
	}
	if pn, ok := o.(*types.PkgName); ok {
		return b.packageObject(pn.Imported())
	}
	if def, ok := b.place(o.Pos(), o.Name()); ok {
		if id, ok := b.byPos[o.Pos()]; ok {
			return id
		}
		id := b.add(goObj{name: o.Name(), kind: objectKind(o), sig: signatureOf(o), doc: b.docs[o.Pos()], owner: receiverName(o), def: def})
		b.byPos[o.Pos()] = id
		b.ix.objs[id].def.obj = id
		return id
	}
	// Outside of the repository: the standard library or a dependency.
	pkg, anchor := "builtin", o.Name()
	if o.Pkg() != nil {
		pkg = o.Pkg().Path()
	}
	if recv := receiverName(o); recv != "" {
		anchor = recv + "." + o.Name()
	}
	key := pkg + "#" + anchor + "|" + objectKind(o)
	if id, ok := b.byName[key]; ok {
		return id
	}
	url := "https://pkg.go.dev/" + pkg
	if v, isVar := o.(*types.Var); !isVar || !v.IsField() {
		url += "#" + anchor
	}
	id := b.add(goObj{name: o.Name(), kind: objectKind(o), sig: signatureOf(o), def: goRef{file: -1}, url: url})
	b.byName[key] = id
	return id
}

func receiverName(o types.Object) string {
	fn, ok := o.(*types.Func)
	if !ok || fn.Signature().Recv() == nil {
		return ""
	}
	if n := namedOf(fn.Signature().Recv().Type()); n != nil {
		return n.Obj().Name()
	}
	return ""
}

func (b *goBuilder) packageObject(p *types.Package) int32 {
	key := "pkg " + p.Path()
	if id, ok := b.byName[key]; ok {
		return id
	}
	o := goObj{name: p.Name(), kind: "pkg", sig: "package " + p.Path(), def: goRef{file: -1}}
	if f := b.pkgDefs[p.Path()]; f != nil {
		if def, ok := b.place(f.Name.Pos(), f.Name.Name); ok {
			o.def = def
		}
		if f.Doc != nil {
			o.doc = truncateRunes(strings.TrimSpace(f.Doc.Text()), 1200)
		}
	} else {
		o.url = "https://pkg.go.dev/" + p.Path()
	}
	id := b.add(o)
	b.byName[key] = id
	return id
}

func (b *goBuilder) add(o goObj) int32 {
	b.ix.objs = append(b.ix.objs, o)
	return int32(len(b.ix.objs) - 1)
}

// collect records every resolved identifier of a file.
func (b *goBuilder) collect(f *ast.File, info *types.Info) {
	calls := map[*ast.Ident]bool{}
	missing := map[*ast.Ident]string{} // names from a package that is not downloaded
	ast.Inspect(f, func(n ast.Node) bool {
		switch x := n.(type) {
		case *ast.CallExpr:
			fun := ast.Unparen(x.Fun)
			switch ie := fun.(type) {
			case *ast.IndexExpr:
				fun = ie.X
			case *ast.IndexListExpr:
				fun = ie.X
			}
			switch fn := fun.(type) {
			case *ast.Ident:
				calls[fn] = true
			case *ast.SelectorExpr:
				calls[fn.Sel] = true
			}
		case *ast.SelectorExpr:
			if id, ok := x.X.(*ast.Ident); ok && info.Uses[x.Sel] == nil {
				if pn, ok := info.Uses[id].(*types.PkgName); ok && b.pkgDefs[pn.Imported().Path()] == nil {
					missing[x.Sel] = pn.Imported().Path()
				}
			}
		}
		return true
	})
	for _, decl := range f.Decls {
		in := int32(-1)
		if fd, ok := decl.(*ast.FuncDecl); ok {
			in = b.object(info.Defs[fd.Name])
		}
		ast.Inspect(decl, func(n ast.Node) bool {
			id, ok := n.(*ast.Ident)
			if !ok || id.Name == "_" {
				return true
			}
			kind := byte('r')
			obj := int32(-1)
			if o := info.Uses[id]; o != nil { // an embedded field is both: the type is what it names
				obj = b.object(o)
			} else if o := info.Defs[id]; o != nil {
				obj, kind = b.object(o), 'd'
			} else if pkg := missing[id]; pkg != "" {
				key := pkg + "#" + id.Name
				var seen bool
				if obj, seen = b.byName[key]; !seen {
					kindName := "type"
					if calls[id] {
						kindName = "func"
					}
					obj = b.add(goObj{name: id.Name, kind: kindName, sig: path.Base(pkg) + "." + id.Name, def: goRef{file: -1}, url: "https://pkg.go.dev/" + pkg + "#" + id.Name})
					b.byName[key] = obj
				}
			} else if o, isDef := info.Defs[id]; isDef && o == nil {
				// `switch x := v.(type)`: x is one variable per case, all at this position.
				obj, kind = b.switchVar(id), 'd'
			}
			ref, inRepo := b.place(id.Pos(), id.Name)
			if obj < 0 || !inRepo {
				return true
			}
			if kind == 'r' && calls[id] {
				kind = 'c'
			}
			ref.obj, ref.in, ref.kind = obj, in, kind
			file := b.ix.files[ref.file]
			b.ix.byFile[file] = append(b.ix.byFile[file], ref)
			b.ix.refs[obj] = append(b.ix.refs[obj], ref)
			return true
		})
	}
}

func (b *goBuilder) switchVar(id *ast.Ident) int32 {
	if obj, ok := b.byPos[id.Pos()]; ok {
		return obj
	}
	def, ok := b.place(id.Pos(), id.Name)
	if !ok {
		return -1
	}
	obj := b.add(goObj{name: id.Name, kind: "var", sig: "var " + id.Name, def: def})
	b.byPos[id.Pos()] = obj
	return obj
}

// implementations links the interfaces of the repository with the types that satisfy them.
func (b *goBuilder) implementations(pkgs []*types.Package) {
	var ifaces, concrete []*types.Named
	for _, p := range pkgs {
		for _, name := range p.Scope().Names() {
			tn, ok := p.Scope().Lookup(name).(*types.TypeName)
			if !ok || tn.IsAlias() {
				continue
			}
			n, ok := tn.Type().(*types.Named)
			if !ok || n.TypeParams().Len() > 0 {
				continue
			}
			if it, isIface := n.Underlying().(*types.Interface); !isIface {
				concrete = append(concrete, n)
			} else if it.NumMethods() > 0 {
				ifaces = append(ifaces, n)
			}
		}
	}
	link := func(x, y types.Object) {
		i, okI := b.byPos[x.Pos()]
		c, okC := b.byPos[y.Pos()]
		if okI && okC && i != c {
			b.ix.impls[i] = append(b.ix.impls[i], c)
			b.ix.impls[c] = append(b.ix.impls[c], i)
		}
	}
	for _, in := range ifaces {
		it := in.Underlying().(*types.Interface)
		for _, cn := range concrete {
			ptr := types.NewPointer(cn)
			if !types.Implements(ptr, it) {
				continue
			}
			link(in.Obj(), cn.Obj())
			for i := 0; i < it.NumMethods(); i++ {
				im := it.Method(i)
				if o, _, _ := types.LookupFieldOrMethod(ptr, false, im.Pkg(), im.Name()); o != nil {
					link(im, o)
				}
			}
		}
	}
}
