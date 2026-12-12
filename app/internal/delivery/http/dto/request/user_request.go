// user_request.go 定义用户相关 HTTP 请求 DTO。
package request

// LoginRequest 用户登录请求体。
type LoginRequest struct {
	Username string `json:"username" binding:"required"`
	Password string `json:"password" binding:"required"`
	DeviceID string `json:"device_id" binding:"required"`
	Platform string `json:"platform" binding:"required,oneof=android ios"`
}

// RegisterRequest 用户注册请求体。
type RegisterRequest struct {
	Username string `json:"username" binding:"required,min=3,max=64"`
	Password string `json:"password" binding:"required,min=6,max=64"`
	Email    string `json:"email" binding:"required,email,max=128"`
	DeviceID string `json:"device_id" binding:"required"`
	Platform string `json:"platform" binding:"required,oneof=android ios"`
}

// SendPhoneOTPRequest 发送手机验证码请求体。
type SendPhoneOTPRequest struct {
	Phone string `json:"phone" binding:"required"`
}

// VerifyPhoneOTPRequest 校验手机验证码并登录请求体。
type VerifyPhoneOTPRequest struct {
	Phone    string `json:"phone" binding:"required"`
	OTP      string `json:"otp" binding:"required"`
	DeviceID string `json:"device_id" binding:"required"`
	Platform string `json:"platform" binding:"required,oneof=android ios"`
}

// WeChatLoginRequest 微信授权 code 登录。
type WeChatLoginRequest struct {
	Code     string `json:"code" binding:"required"`
	DeviceID string `json:"device_id" binding:"required"`
	Platform string `json:"platform" binding:"required,oneof=android ios"`
}

// HuaweiLoginRequest 华为账号一键登录 authorization code。
type HuaweiLoginRequest struct {
	Code     string `json:"code" binding:"required"`
	DeviceID string `json:"device_id" binding:"required"`
	Platform string `json:"platform" binding:"required,oneof=android ios"`
}

// RefreshTokenRequest 刷新 access token 请求体。
type RefreshTokenRequest struct {
	RefreshToken string `json:"refresh_token" binding:"required"`
	DeviceID     string `json:"device_id"`
	SessionID    string `json:"session_id"`
	Platform     string `json:"platform" binding:"omitempty,oneof=android ios"`
}

// VerifyEmailRequest 邮箱验证链接 token。
type VerifyEmailRequest struct {
	Token string `json:"token" binding:"required"`
}

// ForgotPasswordRequest 发起找回密码。
type ForgotPasswordRequest struct {
	Email string `json:"email" binding:"required,email,max=128"`
}

// ResetPasswordRequest 用邮件 token 重置密码。
type ResetPasswordRequest struct {
	Token       string `json:"token" binding:"required"`
	NewPassword string `json:"new_password" binding:"required,max=72"`
}
