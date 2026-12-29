package cmd

import (
	"os"

	"github.com/spf13/cobra"
)

// Version is set at build time via -ldflags "-X github.com/Bhupesh-V/deed/cmd.Version=..." (see ./build)
var Version string = "dev"

// rootCmd represents the base command when called without any subcommands
var rootCmd = &cobra.Command{
	Use:     "deed",
	Short:   "deed is a fast database seeding CLI",
	Long:    `An intuitive, schema-aware synthetic data seeder for targeted database performance tuning.`,
	Version: Version,
}

// Execute adds all child commands to the root command and sets flags appropriately.
func Execute() {
	err := rootCmd.Execute()
	if err != nil {
		os.Exit(1)
	}
}
