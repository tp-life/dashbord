package codelab

import (
	"bufio"
	"bytes"
	"compress/gzip"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"go/ast"
	"go/importer"
	"go/parser"
	"go/token"
	"go/types"
	"io"
	"os"
	"path/filepath"
	"sort"
	"strings"
)

// AnalysisResult is the complete static-analysis output cached in cache.db.
type AnalysisResult struct {
	ModulePath      string          `json:"module_path"`
	Subdir          string          `json:"subdir"`
	Mode            string          `json:"mode"` // typed | syntax_fallback
	FallbackWarning string          `json:"fallback_warning,omitempty"`
	Packages        []PkgInfo       `json:"packages"`
	DepEdges        []DepEdge       `json:"dep_edges"`
	Types           []TypeInfo      `json:"types"`
	Impls           []InterfaceImpl `json:"impls"`
	Entrypoints     []Entrypoint    `json:"entrypoints"`
	CallEdges       []CallEdge      `json:"call_edges"`
	Symbols         []SymbolDef     `json:"symbols"`
	Files           []FileNode      `json:"files"`
	Fingerprint     string          `json:"fingerprint,omitempty"` // of the analyzed files, see sourceFingerprint
}

type PkgInfo struct {
	ImportPath  string   `json:"import_path"`
	RelDir      string   `json:"rel_dir"`
	Name        string   `json:"name"`
	Files       int      `json:"files"`
	LOC         int      `json:"loc"`
	HasTests    bool     `json:"has_tests"`
	InboundDeps int      `json:"inbound_deps"`
	IsCore      bool     `json:"is_core"`
	Imports     []string `json:"imports"`
}

type DepEdge struct {
	From string `json:"from"`
	To   string `json:"to"`
}

type TypeInfo struct {
	Pkg      string   `json:"pkg"`
	Name     string   `json:"name"`
	Kind     string   `json:"kind"` // struct | interface | alias | other
	File     string   `json:"file"`
	Line     int      `json:"line"`
	Methods  []string `json:"methods"`
	RefCount int      `json:"ref_count"`
}

type InterfaceImpl struct {
	InterfacePkg  string `json:"interface_pkg"`
	InterfaceName string `json:"interface_name"`
	ConcretePkg   string `json:"concrete_pkg"`
	ConcreteName  string `json:"concrete_name"`
	ConcreteFile  string `json:"concrete_file"`
	ConcreteLine  int    `json:"concrete_line"`
}

type Entrypoint struct {
	Kind   string `json:"kind"` // main | init | http | grpc
	Name   string `json:"name"`
	Detail string `json:"detail"`
	File   string `json:"file"`
	Line   int    `json:"line"`
}

type CallEdge struct {
	Caller     string `json:"caller"` // pkg.Func or pkg.Type.Method
	CallerFile string `json:"caller_file"`
	CallerLine int    `json:"caller_line"`
	Callee     string `json:"callee"`
	ViaIface   bool   `json:"via_interface"`
	Level      int    `json:"level,omitempty"` // hops from the symbol, only set by ExpandCallGraph
}

type SymbolDef struct {
	Name string `json:"name"`
	Full string `json:"full"`
	Kind string `json:"kind"` // func | method | type | interface
	Pkg  string `json:"pkg"`
	File string `json:"file"`
	Line int    `json:"line"`
	End  int    `json:"end_line"`
}

type FileNode struct {
	Path string `json:"path"`
	Pkg  string `json:"pkg"`
	LOC  int    `json:"loc"`
}

// resolveSafeRepoPath resolves rel inside repoRoot and rejects lexical or symlink escapes.
func resolveSafeRepoPath(repoRoot, rawRel string) (string, string, error) {
	if strings.TrimSpace(repoRoot) == "" {
		return "", "", os.ErrNotExist
	}
	cleanRel := filepath.Clean(strings.TrimPrefix(strings.ReplaceAll(strings.TrimSpace(rawRel), "\\", "/"), "/"))
	if cleanRel == "." || cleanRel == "" || cleanRel == ".." || strings.HasPrefix(cleanRel, ".."+string(os.PathSeparator)) || filepath.IsAbs(cleanRel) {
		return "", "", fmt.Errorf("非法路径")
	}
	realRoot, err := filepath.EvalSymlinks(repoRoot)
	if err != nil {
		return "", "", err
	}
	realRoot, err = filepath.Abs(realRoot)
	if err != nil {
		return "", "", err
	}
	candidate := filepath.Join(realRoot, cleanRel)
	realTarget, err := filepath.EvalSymlinks(candidate)
	if err != nil {
		return "", "", err
	}
	realTarget, err = filepath.Abs(realTarget)
	if err != nil {
		return "", "", err
	}
	if realTarget != realRoot && !strings.HasPrefix(realTarget, realRoot+string(os.PathSeparator)) {
		return "", "", fmt.Errorf("非法路径")
	}
	return realTarget, cleanRel, nil
}

func skipDir(name string) bool {
	return name == "vendor" || name == "node_modules" || name == "testdata" || strings.HasPrefix(name, ".")
}

// sourceFingerprint changes whenever a Go file below the analyzed directory is added, removed or edited.
func sourceFingerprint(repoDir, subdir string) string {
	root := filepath.Join(repoDir, filepath.FromSlash(subdir))
	h := sha256.New()
	_ = filepath.WalkDir(root, func(path string, d os.DirEntry, err error) error {
		if err != nil {
			return nil
		}
		if d.IsDir() {
			if path != root && skipDir(d.Name()) {
				return filepath.SkipDir
			}
			return nil
		}
		if strings.HasSuffix(d.Name(), ".go") {
			if fi, err := d.Info(); err == nil {
				rel, _ := filepath.Rel(root, path)
				fmt.Fprintf(h, "%s|%d|%d\n", rel, fi.Size(), fi.ModTime().UnixNano())
			}
		}
		return nil
	})
	return hex.EncodeToString(h.Sum(nil)[:12])
}

// AnalyzeRepo performs deterministic static analysis of a Go repository (or subdir).
// Uses go/parser + go/types for full type checking and interface implementation resolution,
// and gracefully falls back to AST syntax-only mode when third-party deps or cgo are unavailable.
func AnalyzeRepo(repoDir, subdir string) (*AnalysisResult, error) {
	realRepoDir, err := filepath.EvalSymlinks(repoDir)
	if err != nil {
		return nil, fmt.Errorf("源码目录不存在: %w", err)
	}
	realRepoDir, err = filepath.Abs(realRepoDir)
	if err != nil {
		return nil, err
	}
	repoDir = realRepoDir
	modPath := readModulePath(repoDir)
	scanRoot := repoDir
	if strings.TrimSpace(subdir) != "" {
		safeSub, _, sErr := resolveSafeRepoPath(repoDir, subdir)
		if sErr != nil {
			return nil, fmt.Errorf("无效的子目录: %w", sErr)
		}
		scanRoot = safeSub
	}
	if _, err := os.Stat(scanRoot); err != nil {
		return nil, fmt.Errorf("源码目录不存在: %w", err)
	}

	// Group .go files by directory
	dirFiles := map[string][]string{}
	dirHasTests := map[string]bool{}
	allRelFiles := []FileNode{} // never null: the reader also opens repositories without Go

	err = filepath.WalkDir(scanRoot, func(path string, d os.DirEntry, werr error) error {
		if werr != nil {
			return nil
		}
		if d.Type()&os.ModeSymlink != 0 {
			return nil
		}
		if d.IsDir() {
			if path != scanRoot && skipDir(d.Name()) {
				return filepath.SkipDir
			}
			return nil
		}
		if !strings.HasSuffix(d.Name(), ".go") {
			return nil
		}
		rel, _ := filepath.Rel(repoDir, path)
		rel = filepath.ToSlash(rel)
		dir := filepath.Dir(path)
		if strings.HasSuffix(d.Name(), "_test.go") {
			dirHasTests[dir] = true
			return nil
		}
		dirFiles[dir] = append(dirFiles[dir], path)
		loc := countLines(path)
		allRelFiles = append(allRelFiles, FileNode{Path: rel, LOC: loc})
		return nil
	})
	if err != nil {
		return nil, err
	}

	res := &AnalysisResult{
		ModulePath:  modPath,
		Subdir:      subdir,
		Mode:        "typed",
		Packages:    []PkgInfo{},
		DepEdges:    []DepEdge{},
		Types:       []TypeInfo{},
		Impls:       []InterfaceImpl{},
		Entrypoints: []Entrypoint{},
		CallEdges:   []CallEdge{},
		Symbols:     []SymbolDef{},
		Files:       []FileNode{},
	}

	fset := token.NewFileSet()
	type parsedPkg struct {
		importPath string
		relDir     string
		name       string
		files      []*ast.File
		filePaths  []string
		tpkg       *types.Package
		info       *types.Info
	}
	pkgs := map[string]*parsedPkg{}
	var pkgOrder []string

	dirs := make([]string, 0, len(dirFiles))
	for d := range dirFiles {
		dirs = append(dirs, d)
	}
	sort.Strings(dirs)

	for _, dir := range dirs {
		files := dirFiles[dir]
		sort.Strings(files)
		relDir, _ := filepath.Rel(repoDir, dir)
		relDir = filepath.ToSlash(relDir)
		if relDir == "." {
			relDir = ""
		}
		impPath := modPath
		if relDir != "" {
			if modPath != "" {
				impPath = modPath + "/" + relDir
			} else {
				impPath = relDir
			}
		}
		if impPath == "" {
			impPath = filepath.Base(dir)
		}

		pp := &parsedPkg{importPath: impPath, relDir: relDir}
		for _, fp := range files {
			af, perr := parser.ParseFile(fset, fp, nil, parser.ParseComments)
			if perr != nil || af == nil {
				continue
			}
			if pp.name == "" {
				pp.name = af.Name.Name
			} else if af.Name.Name != pp.name {
				// Skip secondary package names in same dir (e.g. build-tagged tools)
				continue
			}
			pp.files = append(pp.files, af)
			pp.filePaths = append(pp.filePaths, fp)
		}
		if len(pp.files) == 0 {
			continue
		}
		pkgs[impPath] = pp
		pkgOrder = append(pkgOrder, impPath)
	}

	// Attempt go/types type checking across local packages (topological best-effort using local importer).
	typeErrors := 0
	typedPkgs := map[string]*types.Package{}
	stdImp := importer.Default()

	var checkPkg func(impPath string, visiting map[string]bool) *types.Package
	checkPkg = func(impPath string, visiting map[string]bool) *types.Package {
		if tp, ok := typedPkgs[impPath]; ok {
			return tp
		}
		pp, ok := pkgs[impPath]
		if !ok || visiting[impPath] {
			return nil
		}
		visiting[impPath] = true
		defer delete(visiting, impPath)

		info := &types.Info{
			Types:      map[ast.Expr]types.TypeAndValue{},
			Defs:       map[*ast.Ident]types.Object{},
			Uses:       map[*ast.Ident]types.Object{},
			Selections: map[*ast.SelectorExpr]*types.Selection{},
		}
		conf := types.Config{
			IgnoreFuncBodies: false,
			Importer: importerFunc(func(path string) (*types.Package, error) {
				if _, local := pkgs[path]; local {
					if tp := checkPkg(path, visiting); tp != nil {
						return tp, nil
					}
				}
				return stdImp.Import(path)
			}),
			Error: func(error) {},
		}
		tp, terr := conf.Check(impPath, fset, pp.files, info)
		if terr != nil {
			typeErrors++
		}
		if tp != nil {
			pp.tpkg = tp
			pp.info = info
			typedPkgs[impPath] = tp
		}
		return tp
	}

	for _, ip := range pkgOrder {
		checkPkg(ip, map[string]bool{})
	}
	if typeErrors > 0 {
		res.Mode = "syntax_fallback"
		res.FallbackWarning = fmt.Sprintf("%d 个包引用了没有下载的第三方依赖，涉及这些依赖的接口实现和调用关系可能不完整", typeErrors)
	}

	// Collect package stats, dependency graph, types, methods, entrypoints, symbols, and call edges.
	inbound := map[string]int{}
	identRefs := map[string]int{}
	ifaceMethods := map[string]map[string]bool{}    // "pkg.Iface" -> set of method names
	concreteMethods := map[string]map[string]bool{} // "pkg.Type" -> set of method names
	typeLoc := map[string]struct {
		pkg, name, file string
		line            int
	}{}
	typeIndex := map[string]*TypeInfo{}
	filePkgMap := map[string]string{}

	for _, ip := range pkgOrder {
		pp := pkgs[ip]
		impSet := map[string]bool{}
		pkgLOC := 0
		for i, af := range pp.files {
			fp := pp.filePaths[i]
			rel, _ := filepath.Rel(repoDir, fp)
			rel = filepath.ToSlash(rel)
			filePkgMap[rel] = pp.name
			pkgLOC += countLines(fp)

			for _, imp := range af.Imports {
				target := strings.Trim(imp.Path.Value, `"`)
				impSet[target] = true
				if _, isLocal := pkgs[target]; isLocal && target != ip {
					res.DepEdges = append(res.DepEdges, DepEdge{From: ip, To: target})
					inbound[target]++
				}
			}

			// Count identifier references for ranking important types
			ast.Inspect(af, func(n ast.Node) bool {
				if id, ok := n.(*ast.Ident); ok {
					identRefs[id.Name]++
				}
				return true
			})

			// Scan declarations
			for _, decl := range af.Decls {
				switch d := decl.(type) {
				case *ast.GenDecl:
					if d.Tok != token.TYPE {
						continue
					}
					for _, spec := range d.Specs {
						ts, ok := spec.(*ast.TypeSpec)
						if !ok {
							continue
						}
						pos := fset.Position(ts.Pos())
						end := fset.Position(ts.End())
						kind := "other"
						switch tt := ts.Type.(type) {
						case *ast.StructType:
							kind = "struct"
						case *ast.InterfaceType:
							kind = "interface"
							mset := map[string]bool{}
							if tt.Methods != nil {
								for _, f := range tt.Methods.List {
									for _, nm := range f.Names {
										mset[nm.Name] = true
									}
								}
							}
							if len(mset) > 0 {
								ifaceMethods[ip+"."+ts.Name.Name] = mset
							}
						default:
							if ts.Assign.IsValid() {
								kind = "alias"
							}
						}
						key := ip + "." + ts.Name.Name
						typeLoc[key] = struct {
							pkg, name, file string
							line            int
						}{ip, ts.Name.Name, rel, pos.Line}
						if ast.IsExported(ts.Name.Name) {
							ti := &TypeInfo{Pkg: ip, Name: ts.Name.Name, Kind: kind, File: rel, Line: pos.Line, Methods: []string{}}
							typeIndex[key] = ti
						}
						res.Symbols = append(res.Symbols, SymbolDef{
							Name: ts.Name.Name, Full: pp.name + "." + ts.Name.Name,
							Kind: kind, Pkg: ip, File: rel, Line: pos.Line, End: end.Line,
						})
					}

				case *ast.FuncDecl:
					pos := fset.Position(d.Pos())
					end := fset.Position(d.End())
					recvName := receiverTypeName(d)
					full := pp.name + "." + d.Name.Name
					symKind := "func"
					if recvName != "" {
						full = pp.name + "." + recvName + "." + d.Name.Name
						symKind = "method"
						key := ip + "." + recvName
						if concreteMethods[key] == nil {
							concreteMethods[key] = map[string]bool{}
						}
						concreteMethods[key][d.Name.Name] = true
						if ti, ok := typeIndex[key]; ok && ast.IsExported(d.Name.Name) {
							ti.Methods = append(ti.Methods, d.Name.Name)
						}
					}
					res.Symbols = append(res.Symbols, SymbolDef{
						Name: d.Name.Name, Full: full, Kind: symKind, Pkg: ip, File: rel, Line: pos.Line, End: end.Line,
					})

					// Entrypoints: main, init
					if recvName == "" && d.Name.Name == "main" && pp.name == "main" {
						res.Entrypoints = append(res.Entrypoints, Entrypoint{Kind: "main", Name: "main", Detail: ip, File: rel, Line: pos.Line})
					} else if recvName == "" && d.Name.Name == "init" {
						res.Entrypoints = append(res.Entrypoints, Entrypoint{Kind: "init", Name: "init", Detail: ip, File: rel, Line: pos.Line})
					}

					// Scan body for HTTP/gRPC entrypoints and call edges
					if d.Body != nil {
						seenCallee := map[string]bool{}
						ast.Inspect(d.Body, func(n ast.Node) bool {
							call, ok := n.(*ast.CallExpr)
							if !ok {
								return true
							}
							cpos := fset.Position(call.Pos())
							// Detect HTTP / gRPC registrations
							if ep, ok := detectRouteOrGRPC(call, rel, cpos.Line); ok {
								res.Entrypoints = append(res.Entrypoints, ep)
							}
							// Extract call edge
							callee, viaIface := resolveCallee(call, pp.name, pp.info)
							if callee != "" && !seenCallee[callee] {
								seenCallee[callee] = true
								res.CallEdges = append(res.CallEdges, CallEdge{
									Caller:     full,
									CallerFile: rel,
									CallerLine: cpos.Line,
									Callee:     callee,
									ViaIface:   viaIface,
								})
							}
							return true
						})
					}
				}
			}
		}

		imports := make([]string, 0, len(impSet))
		for t := range impSet {
			imports = append(imports, t)
		}
		sort.Strings(imports)
		fullDir := repoDir
		if pp.relDir != "" {
			fullDir = filepath.Join(repoDir, filepath.FromSlash(pp.relDir))
		}
		res.Packages = append(res.Packages, PkgInfo{
			ImportPath: ip,
			RelDir:     pp.relDir,
			Name:       pp.name,
			Files:      len(pp.files),
			LOC:        pkgLOC,
			HasTests:   dirHasTests[fullDir],
			Imports:    imports,
		})
	}

	// Mark core packages (top inbound local deps)
	for i := range res.Packages {
		res.Packages[i].InboundDeps = inbound[res.Packages[i].ImportPath]
		if res.Packages[i].InboundDeps >= 2 {
			res.Packages[i].IsCore = true
		}
	}

	// Finalize exported types sorted by reference count
	for _, ti := range typeIndex {
		ti.RefCount = identRefs[ti.Name]
		sort.Strings(ti.Methods)
		res.Types = append(res.Types, *ti)
	}
	sort.Slice(res.Types, func(i, j int) bool {
		if res.Types[i].RefCount != res.Types[j].RefCount {
			return res.Types[i].RefCount > res.Types[j].RefCount
		}
		return res.Types[i].Name < res.Types[j].Name
	})

	// Resolve interface implementations (types.Implements first, plus AST method-set fallback)
	implSeen := map[string]bool{}
	addImpl := func(ipkg, iname, cpkg, cname string) {
		if ipkg == cpkg && iname == cname {
			return
		}
		k := ipkg + "." + iname + "<-" + cpkg + "." + cname
		if implSeen[k] {
			return
		}
		implSeen[k] = true
		loc := typeLoc[cpkg+"."+cname]
		res.Impls = append(res.Impls, InterfaceImpl{
			InterfacePkg:  ipkg,
			InterfaceName: iname,
			ConcretePkg:   cpkg,
			ConcreteName:  cname,
			ConcreteFile:  loc.file,
			ConcreteLine:  loc.line,
		})
	}

	// Typed interface check
	var allIfaces []struct {
		pkg, name string
		iface     *types.Interface
	}
	var allNamed []struct {
		pkg, name string
		named     *types.Named
	}
	for _, ip := range pkgOrder {
		tp := pkgs[ip].tpkg
		if tp == nil {
			continue
		}
		scope := tp.Scope()
		for _, name := range scope.Names() {
			tn, ok := scope.Lookup(name).(*types.TypeName)
			if !ok {
				continue
			}
			if named, ok := tn.Type().(*types.Named); ok {
				if iface, isIface := named.Underlying().(*types.Interface); isIface {
					if iface.NumMethods() > 0 {
						allIfaces = append(allIfaces, struct {
							pkg, name string
							iface     *types.Interface
						}{ip, name, iface})
					}
				} else {
					allNamed = append(allNamed, struct {
						pkg, name string
						named     *types.Named
					}{ip, name, named})
				}
			}
		}
	}
	for _, ifc := range allIfaces {
		for _, cn := range allNamed {
			if types.Implements(cn.named, ifc.iface) || types.Implements(types.NewPointer(cn.named), ifc.iface) {
				addImpl(ifc.pkg, ifc.name, cn.pkg, cn.name)
			}
		}
	}
	// Syntax-level method-set match (ensures fallback mode still finds implementations!)
	for ikey, reqMethods := range ifaceMethods {
		if len(reqMethods) == 0 {
			continue
		}
		iloc := typeLoc[ikey]
		for ckey, hasMethods := range concreteMethods {
			if _, isIface := ifaceMethods[ckey]; isIface {
				continue
			}
			ok := true
			for m := range reqMethods {
				if !hasMethods[m] {
					ok = false
					break
				}
			}
			if ok {
				cloc := typeLoc[ckey]
				addImpl(iloc.pkg, iloc.name, cloc.pkg, cloc.name)
			}
		}
	}

	// Populate file nodes with pkg names
	sort.Slice(allRelFiles, func(i, j int) bool { return allRelFiles[i].Path < allRelFiles[j].Path })
	for i := range allRelFiles {
		allRelFiles[i].Pkg = filePkgMap[allRelFiles[i].Path]
	}
	res.Files = allRelFiles
	return res, nil
}

// ExpandCallGraph traverses callees (direction="down") or callers (direction="up") up to depth hops.
// Calls through an interface lead to its implementations, and the other way round.
func ExpandCallGraph(res *AnalysisResult, symbol string, direction string, depth int) []CallEdge {
	if res == nil || symbol == "" {
		return nil
	}
	if depth < 1 || depth > 6 {
		depth = 2
	}
	via := interfaceLinks(res, direction)
	frontier := map[string]bool{symbol: true}
	for _, s := range via[symbol] {
		frontier[s] = true
	}
	visited := map[string]bool{}
	for s := range frontier {
		visited[s] = true
	}
	var out []CallEdge
	edgeSeen := map[string]bool{}

	for d := 0; d < depth && len(frontier) > 0; d++ {
		next := map[string]bool{}
		for _, e := range res.CallEdges {
			from, target := e.Caller, e.Callee
			if direction == "up" {
				from, target = e.Callee, e.Caller
			}
			if !matchesShortName(frontier, from) {
				continue
			}
			ek := e.Caller + "->" + e.Callee
			if !edgeSeen[ek] {
				edgeSeen[ek] = true
				e.Level = d + 1
				out = append(out, e)
			}
			for _, t := range append([]string{target}, via[target]...) {
				if t != "" && !visited[t] {
					visited[t] = true
					next[t] = true
				}
			}
		}
		frontier = next
	}
	return out
}

// interfaceLinks maps "pkg.Iface.Method" to the implementing methods (down), or each implementing
// method to the interface methods it may be called through (up).
func interfaceLinks(res *AnalysisResult, direction string) map[string][]string {
	names := map[string]string{}
	for _, p := range res.Packages {
		names[p.ImportPath] = p.Name
	}
	defined := map[string]bool{}
	for _, s := range res.Symbols {
		defined[s.Full] = true
	}
	ifaceCalls := map[string][]string{} // "pkg.Iface" → methods called on it
	seen := map[string]bool{}
	for _, e := range res.CallEdges {
		if i := strings.LastIndex(e.Callee, "."); e.ViaIface && i > 0 && !seen[e.Callee] {
			seen[e.Callee] = true
			ifaceCalls[e.Callee[:i]] = append(ifaceCalls[e.Callee[:i]], e.Callee[i:])
		}
	}
	out := map[string][]string{}
	for _, im := range res.Impls {
		iface := names[im.InterfacePkg] + "." + im.InterfaceName
		for _, method := range ifaceCalls[iface] {
			concrete := names[im.ConcretePkg] + "." + im.ConcreteName + method
			if !defined[concrete] {
				continue
			}
			if direction == "up" {
				out[concrete] = append(out[concrete], iface+method)
			} else {
				out[iface+method] = append(out[iface+method], concrete)
			}
		}
	}
	return out
}

func matchesShortName(set map[string]bool, sym string) bool {
	if set[sym] {
		return true
	}
	if dot := strings.LastIndex(sym, "."); dot >= 0 {
		return set[sym[dot+1:]]
	}
	return false
}

// BuildPrunedContext extracts only the enclosing function, selected lines, related type definitions,
// and direct call edges around (file, startLine..endLine) so AI receives crisp, bounded context.
func BuildPrunedContext(res *AnalysisResult, repoDir, file string, startLine, endLine int) string {
	var sb strings.Builder
	fullPath, _, pErr := resolveSafeRepoPath(repoDir, file)
	var raw []byte
	var err error
	if pErr != nil {
		err = pErr
	} else {
		raw, err = os.ReadFile(fullPath)
	}
	if err == nil {
		lines := strings.Split(strings.ReplaceAll(string(raw), "\r\n", "\n"), "\n")
		if startLine < 1 {
			startLine = 1
		}
		if endLine < startLine {
			endLine = startLine
		}
		// Find enclosing symbol if available
		var enclosing *SymbolDef
		if res != nil {
			for i := range res.Symbols {
				s := &res.Symbols[i]
				if s.File == file && s.Line <= startLine && s.End >= startLine {
					enclosing = s
					break
				}
			}
		}
		lo, hi := startLine-20, endLine+20
		if enclosing != nil {
			lo = enclosing.Line
			hi = max(enclosing.End, endLine)
			if hi-lo > 200 {
				lo = max(lo, startLine-30)
				hi = min(hi, endLine+60)
			}
			sb.WriteString(fmt.Sprintf("所在符号：%s (%s:%d-%d)\n", enclosing.Full, enclosing.File, enclosing.Line, enclosing.End))
		}
		if lo < 1 {
			lo = 1
		}
		if hi > len(lines) {
			hi = len(lines)
		}
		sb.WriteString("相关代码片段：\n```go\n")
		for ln := lo; ln <= hi; ln++ {
			sb.WriteString(fmt.Sprintf("%4d | %s\n", ln, lines[ln-1]))
		}
		sb.WriteString("```\n")

		// Related callees/callers and referenced exported types
		if res != nil && enclosing != nil {
			down := ExpandCallGraph(res, enclosing.Full, "down", 1)
			up := ExpandCallGraph(res, enclosing.Full, "up", 1)
			if len(down) > 0 {
				sb.WriteString("\n调用的函数：")
				names := make([]string, 0, len(down))
				for _, e := range down {
					names = append(names, e.Callee)
				}
				sb.WriteString(strings.Join(names, ", ") + "\n")
			}
			if len(up) > 0 {
				sb.WriteString("调用方：")
				names := make([]string, 0, len(up))
				for _, e := range up {
					names = append(names, e.Caller)
				}
				sb.WriteString(strings.Join(names, ", ") + "\n")
			}
		}
		if res != nil {
			snippet := sb.String()
			var relTypes []string
			for _, t := range res.Types {
				if strings.Contains(snippet, t.Name) {
					relTypes = append(relTypes, fmt.Sprintf("%s (%s, %s:%d, methods: %s)", t.Name, t.Kind, t.File, t.Line, strings.Join(t.Methods, ",")))
					if len(relTypes) >= 8 {
						break
					}
				}
			}
			if len(relTypes) > 0 {
				sb.WriteString("\n涉及核心类型：\n- " + strings.Join(relTypes, "\n- ") + "\n")
			}
		}
	}
	return sb.String()
}

func CompressAnalysis(res *AnalysisResult) ([]byte, error) {
	raw, err := json.Marshal(res)
	if err != nil {
		return nil, err
	}
	var buf bytes.Buffer
	gz := gzip.NewWriter(&buf)
	if _, err := gz.Write(raw); err != nil {
		return nil, err
	}
	if err := gz.Close(); err != nil {
		return nil, err
	}
	return buf.Bytes(), nil
}

func DecompressAnalysis(data []byte) (*AnalysisResult, error) {
	gz, err := gzip.NewReader(bytes.NewReader(data))
	if err != nil {
		return nil, err
	}
	defer gz.Close()
	raw, err := io.ReadAll(gz)
	if err != nil {
		return nil, err
	}
	var res AnalysisResult
	if err := json.Unmarshal(raw, &res); err != nil {
		return nil, err
	}
	return &res, nil
}

// ---------------------------------------------------------------- AST Helpers

type importerFunc func(path string) (*types.Package, error)

func (f importerFunc) Import(path string) (*types.Package, error) { return f(path) }

func readModulePath(repoDir string) string {
	f, err := os.Open(filepath.Join(repoDir, "go.mod"))
	if err != nil {
		return ""
	}
	defer f.Close()
	sc := bufio.NewScanner(f)
	for sc.Scan() {
		line := strings.TrimSpace(sc.Text())
		if strings.HasPrefix(line, "module ") {
			return strings.TrimSpace(strings.TrimPrefix(line, "module "))
		}
	}
	return ""
}

func countLines(path string) int {
	raw, err := os.ReadFile(path)
	if err != nil {
		return 0
	}
	return bytes.Count(raw, []byte("\n")) + 1
}

func receiverTypeName(fn *ast.FuncDecl) string {
	if fn.Recv == nil || len(fn.Recv.List) == 0 {
		return ""
	}
	expr := fn.Recv.List[0].Type
	if star, ok := expr.(*ast.StarExpr); ok {
		expr = star.X
	}
	if idx, ok := expr.(*ast.IndexExpr); ok {
		expr = idx.X
	}
	if idxL, ok := expr.(*ast.IndexListExpr); ok {
		expr = idxL.X
	}
	if id, ok := expr.(*ast.Ident); ok {
		return id.Name
	}
	return ""
}

func detectRouteOrGRPC(call *ast.CallExpr, rel string, line int) (Entrypoint, bool) {
	sel, ok := call.Fun.(*ast.SelectorExpr)
	if !ok {
		return Entrypoint{}, false
	}
	name := sel.Sel.Name
	// HTTP route registrations: HandleFunc, Handle, Get, Post, Put, Delete, Patch, GET, POST, PUT, DELETE, Route
	switch name {
	case "HandleFunc", "Handle", "Get", "Post", "Put", "Delete", "Patch", "GET", "POST", "PUT", "DELETE", "PATCH":
		if len(call.Args) >= 1 {
			if lit, ok := call.Args[0].(*ast.BasicLit); ok && lit.Kind == token.STRING {
				route := strings.Trim(lit.Value, `"`)
				if strings.HasPrefix(route, "/") || strings.Contains(route, " /") {
					return Entrypoint{Kind: "http", Name: name + " " + route, Detail: route, File: rel, Line: line}, true
				}
			}
		}
	}
	// gRPC service registration: Register*Server
	if strings.HasPrefix(name, "Register") && strings.HasSuffix(name, "Server") {
		return Entrypoint{Kind: "grpc", Name: name, Detail: "gRPC service", File: rel, Line: line}, true
	}
	return Entrypoint{}, false
}

// resolveCallee names the called function the way symbols are named: pkg.Func or pkg.Type.Method.
// Without type information it can only return what the source says (e.g. variable.Method).
func resolveCallee(call *ast.CallExpr, curPkg string, info *types.Info) (string, bool) {
	fun := ast.Unparen(call.Fun)
	switch g := fun.(type) { // generic instantiation: F[int](…)
	case *ast.IndexExpr:
		fun = g.X
	case *ast.IndexListExpr:
		fun = g.X
	}
	switch fn := fun.(type) {
	case *ast.Ident:
		if info != nil {
			switch obj := info.Uses[fn].(type) {
			case nil:
			case *types.Func:
				return funcFullName(obj), false
			default:
				return "", false // builtin, type conversion or a function held in a variable
			}
		}
		if types.Universe.Lookup(fn.Name) != nil {
			return "", false
		}
		return curPkg + "." + fn.Name, false
	case *ast.SelectorExpr:
		if info != nil {
			if sel, ok := info.Selections[fn]; ok {
				obj, isFunc := sel.Obj().(*types.Func)
				if !isFunc {
					return "", false // function stored in a struct field
				}
				if types.IsInterface(sel.Recv()) {
					if named := namedOf(sel.Recv()); named != nil && named.Obj().Pkg() != nil {
						return named.Obj().Pkg().Name() + "." + named.Obj().Name() + "." + obj.Name(), true
					}
					return funcFullName(obj), true
				}
				return funcFullName(obj), false
			}
			switch obj := info.Uses[fn.Sel].(type) {
			case nil:
			case *types.Func:
				return funcFullName(obj), false
			default:
				return "", false
			}
		}
		if xid, ok := fn.X.(*ast.Ident); ok {
			return xid.Name + "." + fn.Sel.Name, false
		}
		return fn.Sel.Name, false
	}
	return "", false
}

func funcFullName(fn *types.Func) string {
	name := fn.Name()
	if sig, ok := fn.Type().(*types.Signature); ok && sig.Recv() != nil {
		if named := namedOf(sig.Recv().Type()); named != nil {
			name = named.Obj().Name() + "." + name
		}
	}
	if fn.Pkg() == nil {
		return name
	}
	return fn.Pkg().Name() + "." + name
}

func namedOf(t types.Type) *types.Named {
	if p, ok := types.Unalias(t).(*types.Pointer); ok {
		t = p.Elem()
	}
	named, _ := types.Unalias(t).(*types.Named)
	return named
}
