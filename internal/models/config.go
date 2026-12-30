package models

// Config system config
type Config struct {
	Schema Schema `json:"schema" yaml:"schema"`
	// Redis   Redis   `json:"redis" yaml:"redis"`
	Cors Cors `json:"cors" yaml:"cors"`
	Log  Log  `json:"log" yaml:"log"`
	DB   DB   `json:"db" yaml:"db"`
	// 认证配置（本地认证：users 表 + HS256 JWT）
	Auth AuthConfig `json:"auth" yaml:"auth"`
	//服务对外地址（驱动回调 / 直链等用），i.e. https://example.com
	ServerURL string `json:"server_url" yaml:"server_url"`
	// 离线下载后端（kind=downloader 插件）：选哪个插件 + 下发给它的选项
	Downloader DownloaderConfig `json:"downloader" yaml:"downloader"`
	// 分享链接签名密钥，用于生成和验证分享链接的签名
	SignToken string `json:"sign_token" yaml:"sign_token"`
	// 上传配置
	Upload UploadConfig `json:"upload" yaml:"upload"`
	// 传输服务配置（高带宽上传下载地址）
	Transfer TransferConfig `json:"transfer" yaml:"transfer"`
	// 照片日期解析配置（相册备份按"年/月"归档；不配置时使用内置默认规则）
	PhotoDate PhotoDateConfig `json:"photo_date" yaml:"photo_date"`
	// 离线下载配置（下载器 目标地址校验）
	Download DownloadConfig `json:"download" yaml:"download"`
	// 每 IP 限频配置（令牌桶；缩略图走独立配额，见 middleware/rate_limit.go）
	RateLimit RateLimitConfig `json:"ratelimit" yaml:"ratelimit"`
	// 缩略图尺寸（网格 / 预览两档，见 internal/thumbnail）
	Thumbnail ThumbnailConfig `json:"thumbnail" yaml:"thumbnail"`
	// 驱动插件（默认关闭；开启后宿主会拉起 plugins/<id>/ 下的子进程）
	Plugin PluginConfig `json:"plugin" yaml:"plugin"`
	// MCP 服务（默认关闭；开启后 AI 客户端凭 mcp_tokens 里的令牌连 <path>）
	Mcp McpConfig `json:"mcp" yaml:"mcp"`
}

// 缩略图默认边长（像素）。放在 models 里是为了让 config 与 thumbnail 都能引用，
// 又不产生 config -> thumbnail -> llog -> config 的循环依赖。
const (
	// DefaultThumbnailSmallSize 网格缩略图默认边长
	DefaultThumbnailSmallSize = 200
	// DefaultThumbnailLargeSize 全屏预览缩略图默认边长
	DefaultThumbnailLargeSize = 400
)

// ThumbnailConfig 缩略图尺寸配置
//
// 两档缩略图，客户端用 `GET /api/file/stream/preview?size=small|large` 选择：
//   - Small：网格视图用的边长（像素），默认 200；
//   - Large：全屏预览用的边长（像素），默认 400。
//
// 对应缓存文件名为 {hash}_{边长}.jpg。改尺寸后旧尺寸的缓存文件仍在磁盘上，
// 新尺寸会在首次请求时按需生成（serveThumbnail 触发生成）；<=0 回落默认值。
type ThumbnailConfig struct {
	Small int `json:"small" yaml:"small"`
	Large int `json:"large" yaml:"large"`
}

// RateLimitConfig 每 IP 限频参数
//
// 三组令牌桶，各自独立计量：
//   - endpoint：同一 IP + 同一 endpoint（路径）的请求，突发 Burst、每 RefillMS 补 1 个；
//   - global：同一 IP 的全部请求（缩略图除外），防止换路径刷；
//   - thumbnail：缩略图请求（/api/file/stream/preview 且非 original）单独计量，
//     不与文档预览 / 下载抢额度——一个目录几百张图是正常用法，不应触发 429。
//
// 任一字段 <= 0 时使用内置默认值（见 internal/config.defaultConfig）。
type RateLimitConfig struct {
	EndpointBurst     int `json:"endpoint_burst" yaml:"endpoint_burst"`
	EndpointRefillMS  int `json:"endpoint_refill_ms" yaml:"endpoint_refill_ms"`
	GlobalBurst       int `json:"global_burst" yaml:"global_burst"`
	GlobalRefillMS    int `json:"global_refill_ms" yaml:"global_refill_ms"`
	ThumbnailBurst    int `json:"thumbnail_burst" yaml:"thumbnail_burst"`
	ThumbnailRefillMS int `json:"thumbnail_refill_ms" yaml:"thumbnail_refill_ms"`
}

// DownloadConfig 离线下载配置
type DownloadConfig struct {
	// AllowPrivateHost 允许离线下载指向内网 / 回环 / 链路本地地址的 URL。
	// 默认 false：离线下载由服务端发起请求，公网部署时必须拦这些目标（SSRF）。
	// 自建 / 纯内网部署且确实要"把内网文件拉到网盘"时才开。
	AllowPrivateHost bool `json:"allow_private_host" yaml:"allow_private_host"`
}

// PhotoDateFilenameRule 照片日期文件名解析规则（单条）
// Type 取值（未知类型解析时跳过，保证前后端向前兼容）：
//
//	prefix_segment_date: 前缀+分隔符取 SegmentIndex 段，段内按 YYYYMMDD 或 YYYY-MM-DD 解析
//	prefix_compact_date: 前缀后紧跟 8 位 YYYYMMDD
//	prefix_timestamp:    前缀后紧跟 10 位秒级时间戳
//	leading_timestamp:   文件名开头连续数字，前 10 位为秒级时间戳
type PhotoDateFilenameRule struct {
	Type         string   `json:"type" yaml:"type"`
	Prefixes     []string `json:"prefixes" yaml:"prefixes"`
	SegmentIndex uint32   `json:"segment_index" yaml:"segment_index"`
}

// PhotoDateConfig 照片日期解析配置
type PhotoDateConfig struct {
	// EXIF DateTimeOriginal 是否启用（仅前端相册备份有效），默认 true
	ExifEnabled *bool `json:"exif_enabled" yaml:"exif_enabled"`
	// EXIF 读取文件头上限（字节），默认 262144（256KB）
	ExifHeadReadLimit uint32 `json:"exif_head_read_limit" yaml:"exif_head_read_limit"`
	// 文件名解析规则（顺序敏感，先命中先返回；留空使用内置默认规则）
	FilenameRules []PhotoDateFilenameRule `json:"filename_rules" yaml:"filename_rules"`
	// 时间戳防误判：允许的年份上界偏移（当前年份 + 偏移），默认 1
	TsMaxYearOffset uint32 `json:"ts_max_year_offset" yaml:"ts_max_year_offset"`
}

// AuthConfig 认证配置
// 本地用户表（bcrypt）仍保留；可由 Authentik / 通用 OIDC 作为登录入口。
type AuthConfig struct {
	// 本地认证配置
	Local LocalAuthConfig `json:"local" yaml:"local"`
	// OIDC 登录（Authentik 等）
	OIDC OIDCConfig `json:"oidc" yaml:"oidc"`
}

// LocalAuthConfig 本地认证配置
type LocalAuthConfig struct {
	// JWT 签名密钥（HS256）。留空则首次启动时自动生成 32 字节随机密钥，
	// 持久化到数据目录 jwt_secret 文件（0600 权限），重启后 token 仍有效
	JWTSecret string `json:"jwt_secret" yaml:"jwt_secret"`
	// Token 有效期（小时），默认 720（30 天）
	TokenTTLHours int `json:"token_ttl_hours" yaml:"token_ttl_hours"`
	// LoginEnabled 是否允许本地密码登录；不填时：未启用 OIDC 为 true，启用 OIDC 为 false
	LoginEnabled *bool `json:"login_enabled" yaml:"login_enabled"`
}

// OIDCConfig 外部身份提供方登录配置
//
// 本地 users 表保留；首次 OIDC 登录按 (issuer, subject) 关联本地用户或按配置创建。
type OIDCConfig struct {
	Enabled      bool     `json:"enabled" yaml:"enabled"`
	Issuer       string   `json:"issuer" yaml:"issuer"`
	ClientID     string   `json:"client_id" yaml:"client_id"`
	ClientSecret string   `json:"client_secret" yaml:"client_secret"`
	RedirectURL  string   `json:"redirect_url" yaml:"redirect_url"`
	Scopes       []string `json:"scopes" yaml:"scopes"`
	// AllowedGroups 非空时，只有属于这些 Authentik 组的用户才能登录/建号
	AllowedGroups []string `json:"allowed_groups" yaml:"allowed_groups"`
	// AdminGroups 属于这些组的用户登录时标记为管理员（只升不降；本地 is_admin 仍可手工维护）
	AdminGroups []string `json:"admin_groups" yaml:"admin_groups"`
	// AutoCreateUsers 首次登录是否自动创建本地用户；默认 true
	AutoCreateUsers *bool `json:"auto_create_users" yaml:"auto_create_users"`
	// LinkExistingByUsername 首次 OIDC 登录时，本地已有同名且未绑定 OIDC 的用户是否自动关联；默认 true
	LinkExistingByUsername *bool `json:"link_existing_by_username" yaml:"link_existing_by_username"`
	// DefaultProviderIDs 自动创建用户时默认分配的存储提供者；空则由管理员在后台分配
	DefaultProviderIDs []uint32 `json:"default_provider_ids" yaml:"default_provider_ids"`
}

// UploadConfig 上传配置
type UploadConfig struct {
	// 全局最大并发上传数（所有存储提供者共享），默认 10
	MaxConcurrentUploads int `json:"max_concurrent_uploads" yaml:"max_concurrent_uploads"`
}

// TransferConfig 传输服务配置（高带宽上传下载地址）
type TransferConfig struct {
	// 传输服务地址，为空时使用主服务地址
	ServerURL string `json:"server_url" yaml:"server_url"`
	// 直链下载配置（客户端绕开服务端中转，直接向存储提供者取字节）
	DirectLink DirectLinkConfig `json:"direct_link" yaml:"direct_link"`
}

// DirectLinkConfig 直链下载配置
//
// 只有"单分片 + 未加密 + 驱动实现 DirectLinker"的文件才会下发直链，其余一律走代理；
// 因此开启本项不会改变任何不满足条件文件的下载行为。
type DirectLinkConfig struct {
	// 是否启用，默认 true（nil = 启用）
	Enabled *bool `json:"enabled" yaml:"enabled"`
	// 允许直链的存储提供者类型白名单，写驱动身份（storage_providers.provider_type 的值）；
	// 留空 = 所有实现直链的驱动
	Providers []string `json:"providers" yaml:"providers"`
	// 选源时是否优先挑可直链的提供者，默认 false（不改动现有 sort_order 优先级）
	PreferDirectableProvider bool `json:"prefer_directable_provider" yaml:"prefer_directable_provider"`
}

// Schema http server config
type Schema struct {
	Addr string `json:"addr" yaml:"addr"`
	Port uint32 `json:"port" yaml:"port"`
}

// DB 数据库配置
// Type 取 sqlite3 / postgres / mysql（默认 sqlite3）
type DB struct {
	Type        string `json:"type" yaml:"type"`
	Addr        string `json:"addr" yaml:"addr"`
	Port        int    `json:"port" yaml:"port"`
	User        string `json:"user" yaml:"user"`
	Password    string `json:"password" yaml:"password"`
	Name        string `json:"name" yaml:"name"`
	TablePrefix string `json:"table_prefix" yaml:"table_prefix"`
}

// Log 日志配置
type Log struct {
	Filename   string `json:"filename" yaml:"filename"`       // 文件完整路径
	MaxSize    int    `json:"max_size" yaml:"max_size"`       // 日志文件大小，单位M
	MaxAge     int    `json:"max_age" yaml:"max_age"`         // 保留天数
	MaxBackups int    `json:"max_backups" yaml:"max_backups"` // 保留文件个数
	LocalTime  bool   `json:"local_time" yaml:"local_time"`   // 是否使用本地时间
	Compress   bool   `json:"compress" yaml:"compress"`       // 是否压缩
	Level      string `json:"level" yaml:"level"`             //支持四个等级 debug,info,warn,error
}

// Redis redis config
type Redis struct {
	Addr     string `json:"host" yaml:"host"`
	Port     int    `json:"port" yaml:"port"`
	Password string `json:"password" yaml:"password"`
	DB       int    `json:"db" yaml:"db"`
}

// Cors cors
type Cors struct {
	AllowOrigins []string `json:"allow_origins" yaml:"allow_origins"`
	AllowMethods []string `json:"allow_methods" yaml:"allow_methods"`
	AllowHeaders []string `json:"allow_headers" yaml:"allow_headers"`
}

// DownloaderConfig 离线下载后端配置
//
// 后端以 kind=downloader 插件提供（下载器 / 未来的 qBittorrent …）：插件由
// plugin.enabled + plugin.dir 统一加载，这里只说「用哪个」和「给它什么参数」。
// Options 原样下发给插件（下载器 需要 endpoint / token / timeout），核心不解析。
type DownloaderConfig struct {
	// Plugin 使用哪个 downloader_id 的插件（如 下载器）；留空表示不启用离线下载
	Plugin string `json:"plugin" yaml:"plugin"`
	// Options 传给插件的后端参数
	Options map[string]string `json:"options" yaml:"options"`
}

// PluginConfig 驱动插件配置
//
// 插件与宿主同权限运行（同一用户、同一文件系统），加载一个插件等于授予它
// 读取配置与数据库的权限，所以只放可信来源的二进制。
type PluginConfig struct {
	// Enabled 是否启用插件（默认 false）
	Enabled bool `json:"enabled" yaml:"enabled"`
	// Dir 插件根目录，每个子目录是一个插件（plugin.json + 可执行文件）
	Dir string `json:"dir" yaml:"dir"`
	// HandshakeTimeoutSeconds 拉起插件后等待握手的秒数
	HandshakeTimeoutSeconds int `json:"handshake_timeout_seconds" yaml:"handshake_timeout_seconds"`
	// ConfigureTimeoutSeconds Configure 调用的超时秒数（插件可能在这里登录）
	ConfigureTimeoutSeconds int `json:"configure_timeout_seconds" yaml:"configure_timeout_seconds"`
	// IndexURL 官方插件索引地址（index.json，签名在同 URL + ".sig"）
	IndexURL string `json:"index_url" yaml:"index_url"`
	// PublicKeys 索引签名公钥（base64 raw ed25519）；留空用内置的官方公钥
	PublicKeys []string `json:"public_keys" yaml:"public_keys"`
}

// McpConfig MCP 服务配置
//
// MCP 是对外的第二个入口（AI 客户端连 /mcp），所以默认关闭；开启后仍需
// mcp_tokens 表里的令牌才能访问，令牌可以限定读/写与可见根目录。
// 写操作要「配置 + 令牌」两个开关同时打开才生效。
type McpConfig struct {
	// Enabled 是否启用 MCP 服务（默认 false；关闭时 /mcp 不注册，直接 404）
	Enabled bool `json:"enabled" yaml:"enabled"`
	// Path MCP 端点路径（默认 /mcp，与主服务同端口）
	Path string `json:"path" yaml:"path"`
	// AllowWrite 是否允许写工具（与令牌的 allow_write 是「与」关系）
	AllowWrite bool `json:"allow_write" yaml:"allow_write"`
	// AllowOrigins 允许的浏览器 Origin（防 DNS rebinding）；留空 = 不校验
	AllowOrigins []string `json:"allow_origins" yaml:"allow_origins"`
	// MaxReadBytes 单次 read_text 返回上限（字节），默认 256KB
	MaxReadBytes int `json:"max_read_bytes" yaml:"max_read_bytes"`
	// CallTimeoutSeconds 单次工具调用超时（秒），默认 30
	CallTimeoutSeconds int `json:"call_timeout_seconds" yaml:"call_timeout_seconds"`
	// TokenRatePerMinute 每个令牌每分钟的调用上限（0 = 只受全局限流约束）
	TokenRatePerMinute int `json:"token_rate_per_minute" yaml:"token_rate_per_minute"`
}

// 以下默认值同时被 internal/config（缺省填充）与 internal/mcp（越界收敛）引用，
// 放在 models 里避免 config -> mcp -> config 的循环依赖。
const (
	// DefaultMcpPath MCP 端点默认路径
	DefaultMcpPath = "/mcp"
	// DefaultMcpMaxReadBytes read_text 默认上限（256KB）
	DefaultMcpMaxReadBytes = 256 << 10
	// DefaultMcpCallTimeoutSeconds 工具调用默认超时（秒）
	DefaultMcpCallTimeoutSeconds = 30
	// DefaultMcpTokenRatePerMinute 每令牌默认每分钟配额
	DefaultMcpTokenRatePerMinute = 120
)
