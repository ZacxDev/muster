package server

import (
	"fmt"
	"log"
	"os"
	"strings"

	"github.com/ZacxDev/muster/internal/agents"
	"github.com/ZacxDev/muster/internal/api"
	"github.com/ZacxDev/muster/internal/chiefusage"
	"github.com/ZacxDev/muster/internal/credentials"
	"github.com/ZacxDev/muster/internal/previewchat"
	"github.com/jackc/pgx/v5/pgxpool"
)

// ---------------------------------------------------------------------------
// CHAT INSIDE A PREVIEW: ITS CONFIGURATION (internal/previewchat,
// api.EnablePreviewChat; docs/configuration.md "Chat inside a preview").
//
// 🔴 THE SWITCH IS THE MANAGEMENT KEY'S FILE, MUSTER_OPENROUTER_PROVISIONING_KEY_FILE.
// With it, muster mints ONE OpenRouter key for preview chats (its USD limit
// MUSTER_PREVIEW_CHAT_KEY_LIMIT_USD) and runs every preview chat on it, under
// a per-preview daily cap (MUSTER_PREVIEW_CHAT_DAILY_USD). Without it, every
// <muster-chat> says "Chat isn't set up on this server" and nothing is
// called. A limit, cap or model set without the file is a boot refusal (a
// setting that does nothing).
//
// 🔴 NO FALLBACK KEY. MUSTER_AGENT_OPENROUTER_KEY, the chief sessions' key and
// every owner's own key are never used for a preview chat. The management key
// is read from its file only (there is no plain variable), and never logged.
// ---------------------------------------------------------------------------

// DefaultPreviewChatModels is MUSTER_PREVIEW_CHAT_MODELS' default: three
// inexpensive OpenRouter models that take tools and images, each in
// OpenRouter's catalogue when this was written (every pick and turn is still
// checked against the live catalogue, which fails closed). The first is a
// new chat's.
var DefaultPreviewChatModels = []string{api.DefaultChiefLLMModel, "google/gemini-2.5-flash-lite", "openai/gpt-5-nano"}

// DefaultPreviewChatVisionModel is MUSTER_PREVIEW_CHAT_VISION_MODEL's default.
const DefaultPreviewChatVisionModel = "google/gemini-2.5-flash-lite"

// maxPreviewChatModels bounds the allowlist.
const maxPreviewChatModels = 8

// previewChatConfig is the feature's settings; On exactly when the file is set.
type previewChatConfig struct {
	On bool
	// KeyFile is the management key's file: read when the feature is
	// enabled at boot (readManagementKey), never at configuration time, so
	// the configuration can be checked where the file does not exist yet.
	KeyFile     string
	LimitUSD    float64
	DailyUSD    float64
	Models      []string
	VisionModel string
}

// applyPreviewChat reads the four variables.
func (c *config) applyPreviewChat(getenv func(string) string) error {
	file := strings.TrimSpace(getenv(envPreviewChatProvisioningKeyFile))
	limit := strings.TrimSpace(getenv(envPreviewChatKeyLimitUSD))
	daily := strings.TrimSpace(getenv(envPreviewChatDailyUSD))
	models := strings.TrimSpace(getenv(envPreviewChatModels))
	vision := strings.TrimSpace(getenv(envPreviewChatVisionModel))
	if file == "" {
		var set []string
		for _, v := range []struct{ name, val string }{{envPreviewChatKeyLimitUSD, limit}, {envPreviewChatDailyUSD, daily},
			{envPreviewChatModels, models}, {envPreviewChatVisionModel, vision}} {
			if v.val != "" {
				set = append(set, v.name)
			}
		}
		if len(set) > 0 {
			return fmt.Errorf("%s is set but %s is not: nothing reads it. Set %s to an OpenRouter management key's file "+
				"to turn chat inside previews on, or unset it", strings.Join(set, ", "), envPreviewChatProvisioningKeyFile,
				envPreviewChatProvisioningKeyFile)
		}
		return nil
	}
	pc := previewChatConfig{On: true, KeyFile: file, LimitUSD: previewchat.DefaultKeyLimitUSD,
		DailyUSD: previewchat.DefaultDailyUSD, Models: append([]string(nil), DefaultPreviewChatModels...),
		VisionModel: DefaultPreviewChatVisionModel}
	if limit != "" {
		v, err := positiveUSD(limit)
		if err != nil {
			return fmt.Errorf("invalid %s %q: %v", envPreviewChatKeyLimitUSD, limit, err)
		}
		pc.LimitUSD = v
	}
	if daily != "" {
		v, err := positiveUSD(daily)
		if err != nil {
			return fmt.Errorf("invalid %s %q: %v", envPreviewChatDailyUSD, daily, err)
		}
		pc.DailyUSD = v
	}
	if models != "" {
		pc.Models = nil
		seen := map[string]bool{}
		for _, raw := range strings.Split(models, ",") {
			m, err := fallbackModelOf(strings.TrimSpace(raw))
			if err != nil {
				return fmt.Errorf("invalid %s entry %q: %v", envPreviewChatModels, raw, err)
			}
			id := strings.TrimPrefix(m, agents.OpenRouterModelPrefix)
			if seen[id] {
				return fmt.Errorf("invalid %s: %s is listed twice", envPreviewChatModels, id)
			}
			seen[id] = true
			pc.Models = append(pc.Models, id)
		}
		if len(pc.Models) > maxPreviewChatModels {
			return fmt.Errorf("invalid %s: at most %d models", envPreviewChatModels, maxPreviewChatModels)
		}
	}
	if vision != "" {
		m, err := fallbackModelOf(vision)
		if err != nil {
			return fmt.Errorf("invalid %s %q: %v", envPreviewChatVisionModel, vision, err)
		}
		pc.VisionModel = strings.TrimPrefix(m, agents.OpenRouterModelPrefix)
	}
	c.PreviewChat = pc
	return nil
}

// readManagementKey reads the management key from cfg's file (readFile:
// os.ReadFile). 🔴 The key never appears in an error: the path and the
// reason only.
func readManagementKey(cfg config, readFile func(string) ([]byte, error)) (string, error) {
	b, err := readFile(cfg.PreviewChat.KeyFile)
	if err != nil {
		return "", fmt.Errorf("%s: the file cannot be read: %v", envPreviewChatProvisioningKeyFile, pathErr(err))
	}
	key := strings.TrimSpace(string(b))
	switch {
	case key == "":
		return "", fmt.Errorf("%s: the file is empty", envPreviewChatProvisioningKeyFile)
	case strings.ContainsAny(key, " \t\r\n"):
		return "", fmt.Errorf("%s: the file must hold the key alone, on one line", envPreviewChatProvisioningKeyFile)
	case key == cfg.AgentOpenRouterKey:
		return "", fmt.Errorf("%s holds the same key as MUSTER_AGENT_OPENROUTER_KEY: it must be an OpenRouter MANAGEMENT key, "+
			"which mints the preview chats' own key", envPreviewChatProvisioningKeyFile)
	}
	return key, nil
}

// pathErr is err without anything but the operation's reason.
func pathErr(err error) error {
	if pe, ok := err.(*os.PathError); ok {
		return pe.Err
	}
	return err
}

// e2ePreviewChatAPI, when non-empty, is a fake OpenRouter API base (both the
// key-management API and the messages upstream). ONLY a binary built with
// `-tags e2eterm` sets it (e2eupstreams.go, MUSTER_E2E_OPENROUTER_API), so the
// browser suite never calls the real provider.
var e2ePreviewChatAPI string

// enablePreviewChat wires the feature onto srv (cfg.PreviewChat.On).
func enablePreviewChat(srv *api.Server, cfg config, pool *pgxpool.Pool, logger *log.Logger) error {
	pc := cfg.PreviewChat
	switch {
	case pool == nil:
		return fmt.Errorf("%s: preview chats are kept in the database, and this server has none", envPreviewChatProvisioningKeyFile)
	case len(cfg.ConnectorEncKey) == 0:
		return fmt.Errorf("%s: the minted key is stored sealed with MUSTER_CONNECTOR_ENCRYPTION_KEY, which is unset",
			envPreviewChatProvisioningKeyFile)
	case !cfg.Plugins || len(cfg.PluginOrigins) == 0:
		return fmt.Errorf("%s: chat inside previews needs previews' viewer plugins: set MUSTER_PLUGINS=1 and MUSTER_PLUGIN_ORIGINS",
			envPreviewChatProvisioningKeyFile)
	}
	mgmt, err := readManagementKey(cfg, os.ReadFile)
	if err != nil {
		return err
	}
	sealer, err := credentials.NewServerSealer(cfg.ConnectorEncKey)
	if err != nil {
		return err
	}
	store := previewchat.NewPGStore(pool)
	mgmtAPI, upstream := "", ""
	if e2ePreviewChatAPI != "" {
		mgmtAPI = strings.TrimRight(e2ePreviewChatAPI, "/") + "/v1"
		upstream = strings.TrimRight(e2ePreviewChatAPI, "/")
	}
	keys, err := previewchat.NewKeys(previewchat.KeysConfig{Management: mgmt, LimitUSD: pc.LimitUSD, API: mgmtAPI,
		Store: store, Sealer: sealer, Logger: logger})
	if err != nil {
		return err
	}
	if err := srv.EnablePreviewChat(api.PreviewChat{Store: store, Budget: chiefusage.NewPG(pool), Keys: keys, Models: pc.Models, VisionModel: pc.VisionModel, DailyUSD: pc.DailyUSD,
		Upstream: upstream}); err != nil {
		return err
	}
	logger.Printf("preview chat: on, models %s (images: %s), $%.2f a preview a UTC day, on one minted OpenRouter key limited to $%.2f",
		strings.Join(pc.Models, ", "), pc.VisionModel, pc.DailyUSD, pc.LimitUSD)
	return nil
}
