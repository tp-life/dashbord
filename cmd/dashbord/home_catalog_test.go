package main

import (
	wbworkspace "github.com/tp-life/workbench/workspace"

	"dashbord/internal/trending"
	"dashbord/internal/weekly"
	assetsmod "dashbord/modules/assets"
	booksmod "dashbord/modules/books"
	"dashbord/modules/codelab"
	collectmod "dashbord/modules/collect"
	"dashbord/modules/deploy"
	"dashbord/modules/devtools"
	frpmod "dashbord/modules/frp"
	githubmod "dashbord/modules/github"
	"dashbord/modules/hot"
	"dashbord/modules/localsvc"
	"dashbord/modules/market"
	"dashbord/modules/notes"
	"dashbord/modules/practice"
	"dashbord/modules/projects"
	"dashbord/modules/rss"
	"dashbord/modules/schedule"
	"dashbord/modules/warnings"
)

// defaultHomeCatalog is the declarative home catalog of the system blocks and every builtin module
// main registers (production assembles the same set through newHome / AssembleHome); the frontend
// registry and layout tests compare against it.
var (
	defaultHomeCatalog = wbworkspace.CollectHomeCatalog(
		homeSystemBlocks(),
		(*warnings.Module)(nil),
		(*projects.Module)(nil),
		(*deploy.Server)(nil),
		(*localsvc.Module)(nil),
		(*frpmod.Module)(nil),
		(*schedule.Module)(nil),
		(*notes.Module)(nil),
		(*rss.Module)(nil),
		(*booksmod.Module)(nil),
		(*market.Module)(nil),
		(*hot.Module)(nil),
		(*practice.Module)(nil),
		(*codelab.Module)(nil),
		(*devtools.Module)(nil),
		(*githubmod.Module)(nil),
		(*collectmod.Module)(nil),
		(*assetsmod.Module)(nil),
		(*weekly.Module)(nil),
		(*trending.Module)(nil),
	)
	defaultHomeOrder    = defaultHomeCatalog.Order
	defaultHomeSide     = defaultHomeCatalog.DefaultSide
	defaultBlockFeature = defaultHomeCatalog.BlockFeature
)
