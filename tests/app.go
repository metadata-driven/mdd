package tests

import "github.com/metadata-driven/mdd"

type App struct {
	mdd.Application[Context]
}

func NewApp() *App {
	app, err := mdd.NewApp[App](Meta)
	if err != nil {
		panic(err)
	}
	return app
}
