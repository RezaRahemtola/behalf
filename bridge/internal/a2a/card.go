package a2a

import (
	"encoding/json"
	"fmt"

	sdk "github.com/a2aproject/a2a-go/v2/a2a"
)

// realmCard is p/a2a Card.JSON: an A2A v1 card whose single interface is the
// realm path, plus top-level extension URIs.
type realmCard struct {
	sdk.AgentCard
	Extensions []struct {
		URI string `json:"uri"`
	} `json:"extensions"`
}

// ParseRealmCard decodes a realm's AgentCard() JSON.
func ParseRealmCard(s string) (*sdk.AgentCard, []string, error) {
	var rc realmCard
	if err := json.Unmarshal([]byte(s), &rc); err != nil {
		return nil, nil, fmt.Errorf("agent card json: %w", err)
	}
	if rc.Name == "" || len(rc.Skills) == 0 {
		return nil, nil, fmt.Errorf("agent card: missing name or skills")
	}
	var ext []string
	for _, e := range rc.Extensions {
		ext = append(ext, e.URI)
	}
	c := rc.AgentCard
	return &c, ext, nil
}

// bridgeCard is the realm card served by the bridge: the realm's identity
// and skills, the bridge's interfaces and capabilities.
func bridgeCard(realmJSON, url string, paid bool) (*sdk.AgentCard, error) {
	c, ext, err := ParseRealmCard(realmJSON)
	if err != nil {
		return nil, err
	}
	c.SupportedInterfaces = []*sdk.AgentInterface{
		sdk.NewAgentInterface(url, sdk.TransportProtocolJSONRPC),
		sdk.NewAgentInterface(url, sdk.TransportProtocolHTTPJSON),
	}
	c.Capabilities = sdk.AgentCapabilities{Streaming: true, PushNotifications: true}
	for _, uri := range ext {
		c.Capabilities.Extensions = append(c.Capabilities.Extensions, sdk.AgentExtension{URI: uri})
	}
	if paid {
		c.Capabilities.Extensions = append(c.Capabilities.Extensions, sdk.AgentExtension{
			URI:         X402ExtensionURI,
			Description: "Tasks ask for payment as a Behalf hold (x402 auth-capture on gno).",
		})
	}
	if len(c.DefaultInputModes) == 0 {
		c.DefaultInputModes = []string{"text/plain"}
	}
	if len(c.DefaultOutputModes) == 0 {
		c.DefaultOutputModes = []string{"text/plain"}
	}
	return c, nil
}
