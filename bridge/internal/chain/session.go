package chain

import (
	"context"
	"encoding/json"
	"fmt"
	"strconv"
	"strings"
	"time"

	"github.com/gnolang/gno/tm2/pkg/amino"
	"github.com/gnolang/gno/tm2/pkg/crypto"
	"github.com/gnolang/gno/tm2/pkg/std"
)

// Session is a session account as the auth module reports it.
type Session struct {
	Address    crypto.Address
	PubKey     crypto.PubKey
	Master     crypto.Address
	ExpiresAt  int64 // unix seconds; 0 = never
	SpendLimit std.Coins
	SpendUsed  std.Coins
	Sequence   uint64
	AllowPaths []string
}

// Expired reports whether s is expired at t.
func (s Session) Expired(t time.Time) bool { return s.ExpiresAt != 0 && t.Unix() >= s.ExpiresAt }

type sessionJSON struct {
	BaseSessionAccount struct {
		BaseAccount struct {
			Address   string          `json:"address"`
			PublicKey json.RawMessage `json:"public_key"`
			Sequence  string          `json:"sequence"`
		} `json:"BaseAccount"`
		MasterAddress string `json:"master_address"`
		ExpiresAt     string `json:"expires_at"`
		SpendLimit    string `json:"spend_limit"`
		SpendUsed     string `json:"spend_used"`
	} `json:"BaseSessionAccount"`
	AllowPaths []string `json:"allow_paths"`
}

// ParseSessions decodes the auth/accounts/<addr>/sessions query result.
func ParseSessions(data []byte) ([]Session, error) {
	if s := strings.TrimSpace(string(data)); s == "" || s == "null" {
		return nil, nil
	}
	var raw []sessionJSON
	if err := json.Unmarshal(data, &raw); err != nil {
		return nil, fmt.Errorf("sessions: %w", err)
	}
	out := make([]Session, 0, len(raw))
	for _, r := range raw {
		b := r.BaseSessionAccount
		var s Session
		var err error
		if s.Address, err = crypto.AddressFromBech32(b.BaseAccount.Address); err != nil {
			return nil, fmt.Errorf("session address: %w", err)
		}
		if len(b.BaseAccount.PublicKey) > 0 && string(b.BaseAccount.PublicKey) != "null" {
			if err := amino.UnmarshalJSON(b.BaseAccount.PublicKey, &s.PubKey); err != nil {
				return nil, fmt.Errorf("session %s pubkey: %w", s.Address, err)
			}
		}
		if b.MasterAddress != "" {
			if s.Master, err = crypto.AddressFromBech32(b.MasterAddress); err != nil {
				return nil, fmt.Errorf("session master: %w", err)
			}
		}
		if s.ExpiresAt, err = parseInt(b.ExpiresAt); err != nil {
			return nil, fmt.Errorf("session %s expires_at: %w", s.Address, err)
		}
		seq, err := parseInt(b.BaseAccount.Sequence)
		if err != nil {
			return nil, fmt.Errorf("session %s sequence: %w", s.Address, err)
		}
		s.Sequence = uint64(seq)
		if s.SpendLimit, err = std.ParseCoins(b.SpendLimit); err != nil {
			return nil, fmt.Errorf("session %s spend_limit: %w", s.Address, err)
		}
		if s.SpendUsed, err = std.ParseCoins(b.SpendUsed); err != nil {
			return nil, fmt.Errorf("session %s spend_used: %w", s.Address, err)
		}
		s.AllowPaths = r.AllowPaths
		out = append(out, s)
	}
	return out, nil
}

func parseInt(s string) (int64, error) {
	if s == "" {
		return 0, nil
	}
	return strconv.ParseInt(s, 10, 64)
}

// Sessions lists master's session accounts, expired ones included.
func (c *Client) Sessions(ctx context.Context, master crypto.Address) ([]Session, error) {
	data, err := c.query(ctx, "auth/accounts/"+master.String()+"/sessions", "")
	if err != nil {
		return nil, err
	}
	return ParseSessions([]byte(data))
}

// BlockTime is the latest block's time: the clock expiries and deadlines are
// checked against.
func (c *Client) BlockTime(ctx context.Context) (time.Time, error) {
	st, err := c.rpc.Status(ctx, nil)
	if err != nil {
		return time.Time{}, err
	}
	return st.SyncInfo.LatestBlockTime, nil
}

// BlockTimeAt is the time of the block at height.
func (c *Client) BlockTimeAt(ctx context.Context, height int64) (time.Time, error) {
	b, err := c.rpc.Block(ctx, &height)
	if err != nil {
		return time.Time{}, err
	}
	if b.Block == nil {
		return time.Time{}, fmt.Errorf("block %d: empty", height)
	}
	return b.Block.Header.Time, nil
}
