// everest
// Copyright (C) 2026 The OpenEverest Contributors
//
// Licensed under the Apache License, Version 2.0 (the "License");
// you may not use this file except in compliance with the License.
// You may obtain a copy of the License at
//
// http://www.apache.org/licenses/LICENSE-2.0
//
// Unless required by applicable law or agreed to in writing, software
// distributed under the License is distributed on an "AS IS" BASIS,
// WITHOUT WARRANTIES OR CONDITIONS OF ANY KIND, either express or implied.
// See the License for the specific language governing permissions and
// limitations under the License.

package cli

import (
	"context"
	"fmt"
	"net/http"
	"os"
	"strings"

	"github.com/openeverest/openeverest/api/v2/contract"
	"github.com/openeverest/openeverest/client/v2"
	"github.com/openeverest/openeverest/v2/internal/cli/config"
)

// Session holds resolved credentials for a single Everest context.
type Session struct {
	// Cfg is the config file the session was read from, nil for a session
	// from the environment.
	Cfg *config.Config
	// CtxName is the name of the context in Cfg.
	CtxName string
	Ctx     config.Context
	User    config.User
	Server  config.Server
	// FromEnv is set for a session whose token comes from OPENEVEREST_TOKEN
	// or OPENEVEREST_TOKEN_FILE: it has no refresh token, so it is never
	// refreshed or written to the config file.
	FromEnv bool
}

// LoadSession loads the config, resolves the named context, or when name is
// empty the context OPENEVEREST_CONTEXT names or else the current context,
// and validates the server URL.
func LoadSession(cfgPath, contextName string) (*Session, error) {
	cfg, err := config.Load(cfgPath)
	if err != nil {
		return nil, err
	}

	if contextName == "" {
		contextName = os.Getenv(contract.ContextEnv)
	}
	var (
		ctx config.Context
		ok  bool
	)
	if contextName != "" {
		ctx, ok = cfg.GetContext(contextName)
		if !ok {
			return nil, fmt.Errorf("context %q not found in config", contextName)
		}
	} else {
		contextName = cfg.CurrentContext
		ctx, ok = cfg.GetCurrentContext()
		if !ok {
			return nil, fmt.Errorf("no active context found in config — run 'openeverest auth login' first")
		}
	}

	usr, ok := cfg.GetUser(ctx.User)
	if !ok {
		return nil, fmt.Errorf("user %q not found in config", ctx.User)
	}

	srv, ok := cfg.GetServer(ctx.Server)
	if !ok {
		return nil, fmt.Errorf("server %q not found in config", ctx.Server)
	}

	if err := ValidateServerURL(srv.URL); err != nil {
		return nil, fmt.Errorf("invalid server URL in config: %w", err)
	}

	return &Session{Cfg: cfg, CtxName: contextName, Ctx: ctx, User: usr, Server: srv}, nil
}

// HasSession reports whether an API command would find a session to use,
// without checking it: a token in the environment, a context
// OPENEVEREST_CONTEXT names, or a current context in the config file at
// cfgPath.
func HasSession(cfgPath string) (bool, error) {
	if os.Getenv(contract.TokenEnv) != "" || os.Getenv(contract.TokenFileEnv) != "" || os.Getenv(contract.ContextEnv) != "" {
		return true, nil
	}
	cfg, err := config.Load(cfgPath)
	if err != nil {
		return false, err
	}
	return cfg.CurrentContext != "", nil
}

// ResolveSession resolves the session an API command uses. A context named
// by a flag, contextName, takes precedence over the environment, and the
// environment over the config file:
//
//   - with contextName set, the session is that context's;
//   - with OPENEVEREST_TOKEN or OPENEVEREST_TOKEN_FILE set, the session uses
//     that token against OPENEVEREST_URL, or when it is unset against the
//     server of the context LoadSession resolves;
//   - otherwise it is the context LoadSession resolves. OPENEVEREST_URL must
//     then name that context's server, so the context's tokens are never
//     sent to another one.
func ResolveSession(cfgPath, contextName string) (*Session, error) {
	if contextName != "" {
		return LoadSession(cfgPath, contextName)
	}

	token, err := tokenFromEnv()
	if err != nil {
		return nil, err
	}
	envURL := os.Getenv(contract.URLEnv)

	if token == "" {
		sess, err := LoadSession(cfgPath, "")
		if err != nil {
			return nil, err
		}
		if envURL != "" && NormalizeServerURL(envURL) != NormalizeServerURL(sess.Server.URL) {
			return nil, fmt.Errorf("%s is %s, but context %q is for %s: set %s too, or log in to %s",
				contract.URLEnv, envURL, sess.CtxName, sess.Server.URL, contract.TokenEnv, envURL)
		}
		return sess, nil
	}

	server := envURL
	if server == "" {
		sess, err := LoadSession(cfgPath, "")
		if err != nil {
			return nil, fmt.Errorf("%s is set without %s, and the config names no server: %w", contract.TokenEnv, contract.URLEnv, err)
		}
		server = sess.Server.URL
	} else if err := ValidateServerURL(server); err != nil {
		return nil, fmt.Errorf("invalid %s: %w", contract.URLEnv, err)
	}

	return &Session{
		User:    config.User{AccessToken: token},
		Server:  config.Server{URL: server},
		FromEnv: true,
	}, nil
}

// tokenFromEnv returns the token OPENEVEREST_TOKEN holds, or the one in the
// file OPENEVEREST_TOKEN_FILE names, or "" when neither is set.
func tokenFromEnv() (string, error) {
	token := os.Getenv(contract.TokenEnv)
	file := os.Getenv(contract.TokenFileEnv)
	switch {
	case token != "" && file != "":
		return "", fmt.Errorf("set %s or %s, not both", contract.TokenEnv, contract.TokenFileEnv)
	case token != "":
		return strings.TrimSpace(token), nil
	case file != "":
		data, err := os.ReadFile(file) //nolint:gosec // the user names the file
		if err != nil {
			return "", fmt.Errorf("read %s: %w", contract.TokenFileEnv, err)
		}
		token = strings.TrimSpace(string(data))
		if token == "" {
			return "", fmt.Errorf("%s names an empty file: %s", contract.TokenFileEnv, file)
		}
		return token, nil
	}
	return "", nil
}

// ValidateServerURL returns an error if the URL scheme is not http or https.
func ValidateServerURL(server string) error {
	if !strings.HasPrefix(server, "http://") && !strings.HasPrefix(server, "https://") {
		return fmt.Errorf("server URL must start with http:// or https://")
	}
	return nil
}

// NormalizeServerURL ensures the URL ends with /v1.
func NormalizeServerURL(server string) string {
	server = strings.TrimRight(server, "/")
	if !strings.HasSuffix(server, "/v1") {
		server += "/v1"
	}
	return server
}

// BearerToken returns a request editor that sets the Authorization header.
func BearerToken(token string) client.RequestEditorFn {
	return func(_ context.Context, req *http.Request) error {
		req.Header.Set("Authorization", "Bearer "+token)
		return nil
	}
}
