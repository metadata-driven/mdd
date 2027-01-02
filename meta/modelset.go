package meta

import (
	"fmt"
	"strings"
)

type modelSet struct {
	model        *node
	name         string
	path         string
	previousName string
	previousPath string
	title        string
	description  string
	icon         string
}

func (s *modelSet) Model() Model         { return s.model }
func (s *modelSet) Name() string         { return s.name }
func (s *modelSet) Path() string         { return s.path }
func (s *modelSet) PreviousName() string { return s.previousName }
func (s *modelSet) PreviousPath() string { return s.previousPath }
func (s *modelSet) Title() string        { return s.title }
func (s *modelSet) Description() string  { return s.description }
func (s *modelSet) Icon() string         { return s.icon }

func newModelSet(model *node) *modelSet {
	name := model.text("set")
	if name == "" {
		name = model.name
	}
	if name != "" && (!validTypePath(name) || strings.Contains(name, ".")) {
		panic(fmt.Errorf("%s.set must be a local identifier", model.Path()))
	}
	prefix := ""
	if model.parent.kind == KindModel {
		prefix = model.parent.path + "."
	}
	s := &modelSet{
		model:        model,
		name:         name,
		path:         prefix + name,
		previousName: model.optionalName("previous_set"),
		title:        titleOrName(model.text("set_title"), name),
		description:  model.text("set_description"),
		icon:         model.text("set_icon"),
	}
	if s.previousName != "" {
		s.previousPath = prefix + s.previousName
	}
	return s
}
