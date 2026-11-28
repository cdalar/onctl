package box

import (
	"fmt"
	"log"
	"os"
	"path/filepath"

	"github.com/spf13/viper"
)

// ConfigDir is the .onctl directory onctl reads: file's own directory when
// file names an onctl.yaml, else the working directory's .onctl, else the
// one in the home directory.
func ConfigDir(file string) (string, error) {
	if file != "" {
		if _, err := os.Stat(file); err != nil {
			return "", fmt.Errorf("config file %s: %w", file, err)
		}
		return filepath.Dir(file), nil
	}

	dir, err := os.Getwd()
	if err != nil {
		return "", fmt.Errorf("failed to get working directory: %v", err)
	}

	localConfigPath := filepath.Join(dir, ".onctl")
	homeDir, err := os.UserHomeDir()
	if err != nil {
		return "", fmt.Errorf("failed to get home directory: %v", err)
	}
	homeConfigPath := filepath.Join(homeDir, ".onctl")

	log.Println("[DEBUG] Local Config Path:", localConfigPath)
	log.Println("[DEBUG] Home Config Path:", homeConfigPath)
	if _, err := os.Stat(localConfigPath); err == nil {
		log.Println("[DEBUG] Using local config directory")
		return localConfigPath, nil
	}
	if _, err := os.Stat(homeConfigPath); err == nil {
		log.Println("[DEBUG] Using home config directory")
		return homeConfigPath, nil
	}
	return "", fmt.Errorf("no configuration directory found in current directory or home directory. Please run `onctl init` first")
}

// LoadConfig reads onctl.yaml, file or the one in ConfigDir, into the
// process-wide configuration the providers read, as the CLI does before
// any command. A program using this package calls it once before New,
// or its Clients run on the providers' defaults. Returns the directory
// read.
func LoadConfig(file string) (string, error) {
	if file != "" {
		viper.SetConfigFile(file)
		if err := viper.ReadInConfig(); err != nil {
			return "", fmt.Errorf("failed to read config file %s: %w", file, err)
		}
		log.Println("[DEBUG] Loaded Settings:", viper.AllSettings())
		return filepath.Dir(file), nil
	}

	dir, err := ConfigDir("")
	if err != nil {
		return "", err
	}
	viper.SetConfigName("onctl") // single config file holds settings for every provider
	viper.AddConfigPath(dir)
	if err := viper.ReadInConfig(); err != nil {
		return "", fmt.Errorf("failed to read onctl.yaml in %s: %w", dir, err)
	}
	log.Println("[DEBUG] Loaded Settings:", viper.AllSettings())
	return dir, nil
}
