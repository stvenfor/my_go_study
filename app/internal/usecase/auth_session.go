// auth_session.go 认证域模型：登录成功后的会话凭据。
//
// 历史实现直接以 SupabaseAuthOutput 作为两套后端的返回值；这里收敛成领域模型
// AuthSession，SupabaseAuthOutput 仅保留为类型别名，避免破坏既有调用与测试。
package usecase

// AuthSession 一次成功认证签发的凭据与用户快照。
type AuthSession struct {
	Token        string
	RefreshToken string
	UserID       string
	Username     string
	Email        string
	Status       int16
	Phone        string
	AvatarURL    string
	// EmailVerified 是否已完成邮箱验证（第三方/测试账号按占位规则视为已验证）。
	EmailVerified bool
}
