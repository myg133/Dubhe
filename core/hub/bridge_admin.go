package hub

type PeerSpec struct {
	PeerID         string   `json:"peer_id"`
	CoreID         string   `json:"core_id"`
	Endpoint       string   `json:"endpoint"`
	PublicKey      string   `json:"public_key"`
	CAFile         string   `json:"ca_file,omitempty"`
	AllowedDepts   []string `json:"allowed_depts"`
	MaxSensitivity string   `json:"max_sensitivity,omitempty"`
	Note           string   `json:"note,omitempty"`
	Enabled        *bool    `json:"enabled,omitempty"`
}

type PeerPatch struct {
	CoreID         *string   `json:"core_id,omitempty"`
	Endpoint       *string   `json:"endpoint,omitempty"`
	PublicKey      *string   `json:"public_key,omitempty"`
	CAFile         *string   `json:"ca_file,omitempty"`
	AllowedDepts   *[]string `json:"allowed_depts,omitempty"`
	MaxSensitivity *string   `json:"max_sensitivity,omitempty"`
	Note           *string   `json:"note,omitempty"`
	Enabled        *bool     `json:"enabled,omitempty"`
}

type JoinStartInput struct {
	Endpoint       string   `json:"endpoint"`
	InviteCode     string   `json:"invite_code"`
	AllowedDepts   []string `json:"allowed_depts"`
	MaxSensitivity string   `json:"max_sensitivity,omitempty"`
	Note           string   `json:"note,omitempty"`
	OriginEndpoint string   `json:"origin_endpoint,omitempty"`
}
