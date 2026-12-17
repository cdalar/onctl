package cmd

import (
	"fmt"
	"log"
	"os"

	"github.com/cdalar/onctl/pkg/box"
	"github.com/spf13/cobra"
	"gopkg.in/yaml.v3"
)

type TemplateIndex struct {
	Templates []Template `yaml:"templates"`
}

type Template struct {
	Name        string `yaml:"name"`
	Description string `yaml:"description"`
	Config      string `yaml:"config"`
	Type        string `yaml:"type"`
}

var (
	indexFile string
)

func init() {
	rootCmd.AddCommand(templatesCmd)
	templatesCmd.AddCommand(templatesListCmd)
	templatesListCmd.Flags().StringVarP(&indexFile, "file", "f", "", "local index.yaml file path")
}

var templatesCmd = &cobra.Command{
	Use:     "templates",
	Aliases: []string{"tmpl"},
	Short:   "Manage onctl templates",
	Long:    `List and manage onctl templates from templates.onctl.com, or from ONCTL_TEMPLATES_URL (templates.url in onctl.yaml): a URL or a directory`,
}

var templatesListCmd = &cobra.Command{
	Use:     "list",
	Aliases: []string{"ls"},
	Short:   "List available templates",
	Run: func(cmd *cobra.Command, args []string) {
		var body []byte
		var err error

		if indexFile != "" {
			// Read from local file
			body, err = os.ReadFile(indexFile)
			if err != nil {
				fmt.Printf("Error reading local file %s: %v\n", indexFile, err)
				os.Exit(1)
			}
		} else {
			var from string
			body, from, err = box.ReadTemplate("index.yaml")
			if err != nil {
				fmt.Printf("Error reading the template index %s: %v\n", from, err)
				os.Exit(1)
			}
		}

		// Parse the YAML
		var index TemplateIndex
		err = yaml.Unmarshal(body, &index)
		if err != nil {
			fmt.Println("Error parsing YAML:", err)
			os.Exit(1)
		}

		// Create template for tabwriter
		tmpl := "NAME\tTYPE\tCONFIG\tDESCRIPTION\n{{range .Templates}}{{.Name}}\t{{.Type}}\t{{.Config}}\t{{.Description}}\n{{end}}"

		log.Println("[DEBUG] Templates:", index)
		TabWriter(index, tmpl)
	},
}
