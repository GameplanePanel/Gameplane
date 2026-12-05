package v1alpha1

// TemplateServerAccess contains declarations local to one GameTemplate.
type TemplateServerAccess struct {
	// Permissions map local IDs to ordinary server actions and explicit targets.
	// +kubebuilder:validation:MaxItems=256
	// +listType=map
	// +listMapKey=id
	Permissions []TemplatePermission `json:"permissions,omitempty"`

	// BaseRoleAdditions take effect together when the panel approves the declarations.
	// +kubebuilder:validation:MaxItems=4
	// +listType=map
	// +listMapKey=baseRole
	BaseRoleAdditions []TemplateBaseContribution `json:"baseRoleAdditions,omitempty"`

	// BaseRoleRecommendations require a separate activation for each base.
	// +kubebuilder:validation:MaxItems=4
	// +listType=map
	// +listMapKey=baseRole
	BaseRoleRecommendations []TemplateBaseContribution `json:"baseRoleRecommendations,omitempty"`

	// Roles become available for explicit assignment after publication.
	// +kubebuilder:validation:MaxItems=64
	// +listType=map
	// +listMapKey=id
	Roles []TemplateServerRole `json:"roles,omitempty"`
}

// TemplatePermission maps one stable local ID to one canonical server action.
type TemplatePermission struct {
	// +kubebuilder:validation:Pattern=`^[a-z0-9]([a-z0-9-]*[a-z0-9])?$`
	// +kubebuilder:validation:MaxLength=63
	ID string `json:"id"`
	// +kubebuilder:validation:MinLength=1
	// +kubebuilder:validation:MaxLength=64
	Action string `json:"action"`
	// +optional
	Selector *TemplatePermissionSelector `json:"selector,omitempty"`
}

// TemplatePermissionSelector identifies a field, one named command, or a data path.
// The panel qualifies a selector with the verified effective template on approval.
type TemplatePermissionSelector struct {
	// +kubebuilder:validation:MaxLength=253
	Field string `json:"field,omitempty"`
	// +kubebuilder:validation:MaxLength=63
	ActionID string `json:"actionId,omitempty"`
	// +kubebuilder:validation:MaxLength=512
	Path string `json:"path,omitempty"`
	// +kubebuilder:validation:Enum=exact;subtree
	Mode string `json:"mode,omitempty"`
}

// TemplateBaseContribution targets only the named base, irrespective of the
// cumulative common seed actions of the four shipped roles.
type TemplateBaseContribution struct {
	// +kubebuilder:validation:Enum=viewer;power-user;operator;administrator
	BaseRole string `json:"baseRole"`
	// +kubebuilder:validation:MinItems=1
	// +kubebuilder:validation:MaxItems=256
	// +listType=set
	Permissions []string `json:"permissions"`
}

// TemplateServerRole is an optional named bundle of local permission references.
type TemplateServerRole struct {
	// +kubebuilder:validation:Pattern=`^[a-z0-9]([a-z0-9-]*[a-z0-9])?$`
	// +kubebuilder:validation:MaxLength=63
	ID string `json:"id"`
	// +kubebuilder:validation:MinLength=1
	// +kubebuilder:validation:MaxLength=128
	DisplayName string `json:"displayName"`
	// +kubebuilder:validation:MinItems=1
	// +kubebuilder:validation:MaxItems=256
	// +listType=set
	Permissions []string `json:"permissions"`
}
