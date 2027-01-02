package server

import (
	"encoding/json"
	"fmt"
	"strings"

	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/ZacxDev/muster/internal/api"
	"github.com/ZacxDev/muster/internal/githubapp"
	"github.com/ZacxDev/muster/internal/lander"
)

// The Lander's configuration (docs/lander.md): what it lands on, its own
// GitHub App's private key, and the key its reviewers present. Off unless
// MUSTER_LANDER is set; set, everything it needs must be there, or the server
// refuses to boot: a merge queue that is half configured would look like one
// that has nothing to do.

// parseLander reads the three; nil when the Lander is off.
func parseLander(getenv func(string) string) (*api.LanderConfig, error) {
	raw := strings.TrimSpace(getenv(envLander))
	if raw == "" {
		return nil, nil
	}
	// owner_id is the App's, not the queue's: taken out before the queue's own
	// strict reading.
	var all map[string]json.RawMessage
	if err := json.Unmarshal([]byte(raw), &all); err != nil {
		return nil, fmt.Errorf("%s: not a JSON object: %v", envLander, err)
	}
	c := &api.LanderConfig{ReviewKey: strings.TrimSpace(getenv(envLanderReviewKey))}
	if err := json.Unmarshal(all["owner_id"], &c.OwnerID); err != nil || c.OwnerID <= 0 {
		return nil, fmt.Errorf("%s: owner_id is the numeric GitHub id of the account that owns the repository", envLander)
	}
	delete(all, "owner_id")
	rest, err := json.Marshal(all)
	if err != nil {
		return nil, fmt.Errorf("%s: %v", envLander, err)
	}
	if c.Config, err = lander.ParseConfig(string(rest)); err != nil {
		return nil, fmt.Errorf("%s: %v", envLander, err)
	}
	if c.AppKey, err = githubapp.ParsePrivateKey(getenv(envLanderAppKey)); err != nil {
		return nil, fmt.Errorf("%s: the private key of the Lander's own GitHub App: %v", envLanderAppKey, err)
	}
	if len(c.ReviewKey) < 32 {
		return nil, fmt.Errorf("%s: set a random value of at least 32 characters; the reviewers' machine presents it", envLanderReviewKey)
	}
	return c, nil
}

// enableLander wires the Lander, when it is configured.
func enableLander(cfg config, srv *api.Server, pool *pgxpool.Pool) error {
	if cfg.Lander == nil {
		return nil
	}
	if pool == nil {
		return fmt.Errorf("%s is set, and the Lander needs a database (%s)", envLander, envDatabase)
	}
	if err := srv.EnableLander(*cfg.Lander, lander.NewPG(pool)); err != nil {
		return fmt.Errorf("%s: %w", envLander, err)
	}
	return nil
}

// landerBanner is the boot log's line.
func landerBanner(c config) string {
	if c.Lander == nil {
		return "lander: OFF (" + envLander + " is unset)"
	}
	return fmt.Sprintf("lander: ON for %s, branch %s, as GitHub App %d, reviewed by %s ("+envLander+"); it starts in mode %q unless its owner chose another on its page",
		c.Lander.Repo, c.Lander.Base, c.Lander.AppID, strings.Join(c.Lander.Pair(), " and "), c.Lander.Mode)
}
