package types

// Only these public terms, never the domain credentials, reach a browser.
type DepositOptions struct {
	Currency   string `json:"currency"`
	Units      int64  `json:"units"`
	Origin     string `json:"origin"`
	Asset      string `json:"asset,omitempty"`
	AssetUnits int64  `json:"asset_units,omitempty"`
	ChainID    int64  `json:"chain_id"`
	Token      string `json:"token,omitempty"`
}

type DepositResult struct {
	Address   string `json:"address,omitempty"`
	Chain     string `json:"chain,omitempty"`
	URL       string `json:"url,omitempty"`
	ExpiresAt string `json:"expires_at,omitempty"`
}
