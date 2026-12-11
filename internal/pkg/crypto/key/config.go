// Package key 提供密钥管理和密钥派生相关的功能。
//
// 本包实现了基于 HKDF（HMAC-based Key Derivation Function）的密钥派生机制，
// 支持从主密钥（master key）派生出多个子密钥。主要组件包括：
//
//   - PasswordBook: 密码本，提供用于密钥派生的盐值数据
//   - SecretKeyProvider: 主密钥提供者接口，支持从配置文件或通过外部 KMS 命令获取主密钥
//   - KeyDerivation: 密钥派生器，使用 HKDF-SHA256 从主密钥和密码本派生子密钥
//
// 密钥派生流程：
//  1. 从 SecretKeyProvider 获取主密钥（master key）
//  2. 从 PasswordBook 的指定偏移位置读取盐值（salt）
//  3. 使用 HKDF-SHA256 算法派生指定长度的子密钥
//
// 安全注意事项：
//   - 主密钥应妥善保管，生产环境建议使用 KMS 服务
//   - 密码本应定期更换，避免使用默认密码本
//   - 不同的子密钥应使用不同的偏移位置，确保密钥独立性
package key

import (
	"time"

	"github.com/go-playground/validator/v10"
	"github.com/spf13/viper"
	"zhongkuisec.com/zhongkui/internal/pkg/config"
)

// PREFIX 定义配置项的前缀，所有密钥相关配置项都以 "crypto." 开头
// 例如：crypto.source, crypto.parent_secret_key 等
const Prefix = "crypto"

// Config 定义密钥管理相关的配置项。
//
// 配置项说明：
//   - Source: 主密钥来源，支持 "config"（配置文件）或 "kms"（密钥管理服务）
//   - ParentSecretKey: 当 Source 为 "config" 时，主密钥的明文值
//   - PasswordBookPath: 密码本文件路径，为空时使用内置默认密码本
//
// 安全建议：
//   - 生产环境应将 Source 设置为 "kms" 并使用专业的密钥管理服务
//   - 避免在配置文件中明文存储 ParentSecretKey
//   - 密码本文件应设置严格的文件权限（如 0600）
type Config struct {
	// Source 主密钥来源
	// 可选值：
	//   - "config": 从配置文件的 ParentSecretKey 字段读取（不推荐用于生产）
	//   - "kms": 执行 KMS 命令获取（推荐用于生产环境）
	// 默认值："config"
	Source string `mapstructure:"source" default:"config" binding:"enum=cryptoSource" comment:"主密钥来源：config（配置文件）或 kms（密钥管理服务）"`

	// ParentSecretKey 主密钥（仅当 Source="config" 时有效）
	// 这是用于派生子密钥的根密钥，应妥善保管。
	// source=config 时必填，且须满足 secretKey 标签的强度要求（≥32 字节随机值、
	// 不能是配置模板占位值）；source=kms 时不校验本字段。
	ParentSecretKey string `mapstructure:"parent_secret_key" binding:"required_if=Source config,secretKey" comment:"主密钥明文值（仅当 source 为 config 时使用）"`

	// PasswordBookPath 密码本文件路径
	// 密码本是一个固定大小（65536 字节）的随机数据文件，用于提供密钥派生的盐值
	// 为空时使用内置的默认密码本（不推荐用于生产）
	// 可通过 'zki create password-book' 命令生成新的密码本
	PasswordBookPath string `mapstructure:"password_book_path" comment:"密码本文件路径，用于提供密钥派生的盐值"`

	// KMS KMS 主密钥获取配置（仅当 Source="kms" 时生效）
	KMS KMSConfig `mapstructure:"kms" comment:"KMS 主密钥获取配置（仅当 source 为 kms 时生效）"`
}

// KMSConfig 定义通过外部命令从 KMS 获取主密钥的配置。
//
// 该方式不绑定具体厂商：可对接 aws/aliyun/vault 等 KMS CLI，也可指向自定义取密钥脚本。
// 命令的标准输出（去掉首尾空白）即主密钥明文；进程启动后首次取值时执行一次并缓存在内存中。
type KMSConfig struct {
	// Command 获取主密钥的外部命令及其参数（argv 形式，不经过 shell）
	Command []string `mapstructure:"command" comment:"获取主密钥的外部命令（argv 形式，标准输出为主密钥明文，仅当 source 为 kms 时使用）"`

	// Timeout 命令执行超时时间
	Timeout time.Duration `mapstructure:"timeout" default:"10s" comment:"KMS 命令执行超时时间"`
}

// DescribeConfig 返回配置项的描述信息，用于生成配置文档
func DescribeConfig() config.ConfigDescriptions {
	return config.DescribeConfig[Config](Prefix)
}

// ExtractConfig 从 viper 实例中提取密钥配置
//
// 参数：
//   - v: viper 实例，通常包含从配置文件和命令行参数加载的配置
//
// 返回值：
//   - *Config: 提取的配置对象
//   - error: 配置提取或验证失败时返回错误
func ExtractConfig(viper *viper.Viper, validate *validator.Validate) (*Config, error) {
	return config.ExtractConfig[Config](viper, validate, Prefix)
}
