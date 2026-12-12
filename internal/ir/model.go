// Package ir defines the normalized domain Intermediate Representation (IR)
// between raw OpenAPI 3.0.3 documents and Go SDK code generation.
package ir

// Spec is the complete intermediate representation of an API specification.
type Spec struct {
	Title       string
	Version     string
	Description string
	Types       []*TypeDef
	Operations  []*Operation
	Services    []*Service // Populated by the service-grouping transform pass.
}

// TypeDefKind classifies top-level named types in the IR.
type TypeDefKind string

const (
	TypeDefStruct      TypeDefKind = "struct"
	TypeDefScalar      TypeDefKind = "scalar"
	TypeDefEnum        TypeDefKind = "enum"
	TypeDefUnion       TypeDefKind = "union"
	TypeDefRawJSON     TypeDefKind = "raw_json"
	TypeDefResultsPage TypeDefKind = "results_page"
	TypeDefExternal    TypeDefKind = "external"
)

// TypeDef represents a named top-level schema.
type TypeDef struct {
	UUIDAlternative string // Raw name of the other branch of a UUID-or-string override.
	RawName         string
	GoName          string
	Description     string
	Kind            TypeDefKind

	// Populated when Kind == TypeDefStruct.
	Fields []*Field

	// Populated when Kind == TypeDefScalar or TypeDefEnum.
	BaseType TypeRef

	// Populated when Kind == TypeDefEnum.
	EnumValues []*EnumValue

	// Populated when Kind == TypeDefUnion.
	Union *UnionDef

	// Populated when Kind == TypeDefResultsPage.
	PageItem TypeRef

	// Populated when Kind == TypeDefExternal (via config override).
	ExternalGoType string
	ExternalImport string
}

// TypeRefKind classifies a type reference used by a field, param, or response.
type TypeRefKind string

const (
	TypeRefPrimitive TypeRefKind = "primitive"
	TypeRefNamed     TypeRefKind = "named"
	TypeRefArray     TypeRefKind = "array"
	TypeRefMap       TypeRefKind = "map"
	TypeRefExternal  TypeRefKind = "external"
	TypeRefPage      TypeRefKind = "page"
)

// PrimitiveKind identifies a built-in scalar/format type.
type PrimitiveKind string

const (
	PrimString   PrimitiveKind = "string"
	PrimBool     PrimitiveKind = "bool"
	PrimInt8     PrimitiveKind = "int8"
	PrimInt16    PrimitiveKind = "int16"
	PrimInt32    PrimitiveKind = "int32"
	PrimInt64    PrimitiveKind = "int64"
	PrimUint     PrimitiveKind = "uint"
	PrimUint8    PrimitiveKind = "uint8"
	PrimUint16   PrimitiveKind = "uint16"
	PrimUint32   PrimitiveKind = "uint32"
	PrimUint64   PrimitiveKind = "uint64"
	PrimFloat32  PrimitiveKind = "float32"
	PrimFloat64  PrimitiveKind = "float64"
	PrimBytes    PrimitiveKind = "bytes"    // base64-encoded string (format: byte)
	PrimUUID     PrimitiveKind = "uuid"     // format: uuid -> uuid.UUID
	PrimDateTime PrimitiveKind = "datetime" // format: date-time -> time.Time
	PrimIP       PrimitiveKind = "ip"       // format: ip -> netip.Addr
	PrimIPv4     PrimitiveKind = "ipv4"     // format: ipv4 -> netip.Addr
	PrimIPv6     PrimitiveKind = "ipv6"     // format: ipv6 -> netip.Addr
	PrimRawJSON  PrimitiveKind = "raw_json" // untyped schema -> jsontext.Value
)

// Constraints describes checks beyond those enforced by the Go type.
type Constraints struct {
	Minimum, Maximum        *float64
	MinLength, MaxLength    *int
	MinItems, MaxItems      *int
	UniqueItems             bool
	Pattern, ExcludePattern string
	URI                     bool
	Enum                    []string
}

// TypeRef describes the type of a field, parameter, return value, or container element.
type TypeRef struct {
	Constraints  Constraints
	Kind         TypeRefKind
	Primitive    PrimitiveKind // Also populated for named scalars and enums by transform.
	Named        string        // RawName of TypeDef when Kind == TypeRefNamed.
	GoName       string        // Resolved Go type name (set by transform).
	Elem         *TypeRef      // Element type for TypeRefArray, TypeRefMap value, or TypeRefPage.
	ElemNullable bool          // True when array elements are nullable (e.g. []*int64).
	ExternalType string        // Go type expression when Kind == TypeRefExternal.
	Import       string        // Optional import path for TypeRefExternal.
}

// IsSliceOfUint8 reports whether this TypeRef is an array of uint8 values,
// which requires `format:array` in encoding/json/v2 so it encodes as a JSON array
// of numbers instead of a base64 string.
func (t TypeRef) IsSliceOfUint8() bool {
	return t.Kind == TypeRefArray && !t.ElemNullable &&
		t.Elem != nil && t.Elem.Kind == TypeRefPrimitive && t.Elem.Primitive == PrimUint8
}

// IsReferenceType reports whether nil is already the zero value of this Go type
// (slices, maps, raw JSON), meaning no extra pointer indirection is needed for optionality.
func (t TypeRef) IsReferenceType() bool {
	switch t.Kind {
	case TypeRefArray, TypeRefMap:
		return true
	case TypeRefPrimitive:
		return t.Primitive == PrimBytes || t.Primitive == PrimRawJSON
	default:
		return false
	}
}

// Field describes a struct property.
type Field struct {
	JSONName    string
	DefaultJSON string // Compact JSON, empty when the schema declares no default.
	GoName      string
	Description string
	Type        TypeRef
	Required    bool
	Nullable    bool
	Pointer     bool // Emit as *T.
	OmitZero    bool // Include ",omitzero" in json struct tag.
}

// EnumValue describes one member of a scalar enum.
type EnumValue struct {
	RawValue    string // String literal or integer literal as text.
	IsInt       bool
	GoName      string
	Description string
}

// UnionEncoding identifies how a sum type is represented in JSON.
type UnionEncoding string

const (
	UnionTagged   UnionEncoding = "tagged"   // Common discriminant field (internal & adjacent variants).
	UnionExternal UnionEncoding = "external" // Single outer key wrapping payload: {"variant": ...}.
	UnionUntagged UnionEncoding = "untagged" // Discriminated structurally without a tag field.
)

// VariantShape classifies how an individual union variant carries its fields.
type VariantShape string

const (
	VariantUnit           VariantShape = "unit"            // Tag only, no payload fields.
	VariantStruct         VariantShape = "struct"          // Tag + sibling fields in same object.
	VariantAdjacentValue  VariantShape = "adjacent_value"  // Tag + single "value" field (scalar/ref/array).
	VariantAdjacentObject VariantShape = "adjacent_object" // Tag + "value" field holding inline object fields.
	VariantExternal       VariantShape = "external"        // Outer key = TagValue, value = ValueType.
	VariantUntagged       VariantShape = "untagged"        // No tag; payload = ValueType.
)

// UnionDef describes a sum type rendered as a wrapper struct with a sealed interface.
type UnionDef struct {
	Encoding      UnionEncoding
	TagField      string // Discriminant JSON key for UnionTagged (e.g. "type", "kind", "state").
	InterfaceName string // Exported sealed interface name (e.g. "DiskBackendVariant").
	UnknownGoName string // Forward-compatibility fallback variant struct name.
	Variants      []*UnionVariant
}

// UnionVariant describes one case of a UnionDef.
type UnionVariant struct {
	TagValue      string // JSON discriminant value, outer key, or untagged title.
	ShortName     string // Short Go suffix (e.g. "Local", "Distributed").
	GoName        string // Full Go struct name (e.g. "DiskBackendLocal").
	Description   string
	Shape         VariantShape
	Fields        []*Field // For VariantStruct and VariantAdjacentObject.
	ValueType     *TypeRef // For VariantAdjacentValue, VariantExternal, VariantUntagged.
	ValueKey      string   // JSON key for adjacent value (usually "value").
	ValueRequired bool
	ValueNullable bool
	ValuePointer  bool     // Emit the adjacent payload as *T.
	ValueOmitZero bool     // Omit an absent adjacent payload from JSON.
	FamilyFields  []*Field // Required IP fields distinguishing untagged variants.
}

// Service represents a node in the hierarchical client service tree (e.g. System -> Networking).
type Service struct {
	Tag         string // Full OpenAPI tag (e.g. "system/networking"), empty for parent-only groups like "system".
	Segment     string // Path segment (e.g. "networking").
	FieldName   string // Field name on parent struct (e.g. "Networking").
	GoTypeName  string // Service struct name (e.g. "SystemNetworkingService").
	FileName    string // Output file name (e.g. "service_system_networking_gen.go").
	Description string
	Subservices []*Service
	Operations  []*Operation
}

// ParamLocation identifies where an HTTP parameter is transmitted.
type ParamLocation string

const (
	ParamPath   ParamLocation = "path"
	ParamQuery  ParamLocation = "query"
	ParamHeader ParamLocation = "header"
)

// Param describes a path, query, or header parameter on an operation.
type Param struct {
	RawName     string
	GoName      string
	Location    ParamLocation
	Description string
	Type        TypeRef
	Required    bool
	Nullable    bool
	Pointer     bool
	OmitEmpty   bool // An empty string omits this query parameter or header.
}

// BodyKind identifies how an operation's request body is encoded.
type BodyKind string

const (
	BodyNone   BodyKind = "none"
	BodyJSON   BodyKind = "json"
	BodyForm   BodyKind = "form"
	BodyBinary BodyKind = "binary"
)

// RequestBody describes an operation's HTTP request payload.
type RequestBody struct {
	Kind        BodyKind
	Description string
	Required    bool
	Pointer     bool     // Preserve absence unless the body type already supports nil.
	Type        TypeRef  // Used for BodyJSON and BodyForm.
	FormFields  []*Field // Resolved after overrides.
}

// ResponseKind identifies how an operation's successful HTTP response is decoded.
type ResponseKind string

const (
	ResponseEmpty     ResponseKind = "empty"
	ResponseJSON      ResponseKind = "json"
	ResponsePage      ResponseKind = "page"
	ResponseRaw       ResponseKind = "raw"
	ResponseRedirect  ResponseKind = "redirect"
	ResponseWebSocket ResponseKind = "websocket"
)

// ResponseDef describes an operation's success response.
type ResponseDef struct {
	Kind        ResponseKind
	StatusCodes []int
	Type        TypeRef
	PageItem    TypeRef // Set when Kind == ResponsePage.
	Pointer     bool    // Return a pointer for non-reference JSON values and pages.
}

// PathPart is a literal or parameter within one URL segment, e.g. {id}.json.
type PathPart struct {
	Literal string
	Param   *Param
}

// Operation describes a single HTTP API endpoint.
type Operation struct {
	OperationID    string
	Method         string
	Path           string
	Tag            string
	Summary        string
	Description    string
	Deprecated     bool
	GoMethodName   string // Set by transform (e.g. "List", "Create", "BGPConfigList").
	ParamsTypeName string // Set by transform (e.g. "InstanceListParams").
	HasParams      bool   // True for operations with parameters or a body.
	PathSegments   [][]PathPart
	Params         []*Param
	Body           RequestBody
	Response       ResponseDef
	PageToken      *Param // The actual query parameter for paginated responses.
}
