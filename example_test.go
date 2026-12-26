package esperanto_test

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"os"

	"github.com/1942ILSX/Esperanto"
	"github.com/1942ILSX/Esperanto/backend/sqlite"
	"github.com/1942ILSX/Esperanto/config"
	"github.com/1942ILSX/Esperanto/config/fileconfig"
	"github.com/1942ILSX/Esperanto/core"
	"github.com/1942ILSX/Esperanto/ui"
)

// A desktop application can own project selection while keeping the file
// provider's identity, paths and remote aliases.
type profile struct {
	fileconfig.Provider
	project string
}

func (p profile) DefaultProject() string { return p.project }

func ExampleApp() {
	home, err := os.MkdirTemp("", "esperanto-example-")
	if err != nil {
		panic(err)
	}
	defer os.RemoveAll(home)

	var out bytes.Buffer
	app := esperanto.App{
		Config:  profile{fileconfig.At(config.Paths{Home: home}), "atlas"},
		Backend: sqlite.New(),
		UI:      ui.Files(),
		Stdout:  &out,
	}
	ctx := context.Background()
	code := app.Run(ctx, []string{"--as", "Mira", "post", "A shared note", "--json"})
	var result core.Result
	if err := json.Unmarshal(out.Bytes(), &result); err != nil {
		panic(err)
	}
	fmt.Println(code, result.Project.Name, result.Post.ID, result.Post.Author)
	// Output: 0 atlas P0001 Mira
}
