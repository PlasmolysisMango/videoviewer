package telegram

import (
	"errors"
	"fmt"
	"time"

	"github.com/gotd/td/tgerr"
)

var (
	ErrNotConfigured = errors.New("telegram: 尚未填写 api_id/api_hash")
	ErrNotLoggedIn   = errors.New("telegram: 尚未登录 Telegram")
	ErrLoginBusy     = errors.New("telegram: 已有登录流程进行中，请稍候")
	ErrLoginStage    = errors.New("telegram: 登录阶段不匹配，请重新开始")
	ErrBotMissing    = errors.New("telegram: 尚未在设置中填写机器人用户名")
	ErrTokenNotFound = errors.New("telegram: 播放地址已失效，请重新打开")
	ErrNoMedia       = errors.New("telegram: 该内容没有可播放的媒体")

	ErrLinkInvalid      = errors.New("telegram: 链接格式不正确")
	ErrChannelNotFound  = errors.New("telegram: 找不到该频道")
	ErrChannelPrivate   = errors.New("telegram: 频道不存在或当前账号无权访问")
	ErrChannelNotJoined = errors.New("telegram: 尚未加入该频道")
	ErrPostNotFound     = errors.New("telegram: 找不到该帖子")
	ErrJoinApproval     = errors.New("telegram: 该频道需要管理员审批，加入申请已发送")
	ErrJoinLimit        = errors.New("telegram: 账号加入的频道已达上限")
)

// FloodWaitError 表示 Telegram 要求等待一段时间（风控）。
type FloodWaitError struct {
	Wait time.Duration
}

func (e *FloodWaitError) Error() string {
	return fmt.Sprintf("telegram: 触发频率限制，请等待 %s", e.Wait.Round(time.Second))
}

// friendlyError 把常见的 MTProto 错误翻译成可直接展示的中文提示。
func friendlyError(err error) error {
	if err == nil {
		return nil
	}
	if wait, ok := tgerr.AsFloodWait(err); ok {
		return &FloodWaitError{Wait: wait}
	}
	switch {
	case tgerr.Is(err, "PHONE_CODE_INVALID"), tgerr.Is(err, "PHONE_CODE_EMPTY"),
		tgerr.Is(err, "PHONE_CODE_EXPIRED"):
		return fmt.Errorf("telegram: 验证码无效或已过期")
	case tgerr.Is(err, "PASSWORD_HASH_INVALID"):
		return fmt.Errorf("telegram: 两步验证密码错误")
	case tgerr.Is(err, "API_ID_INVALID"), tgerr.Is(err, "API_ID_PUBLISHED_FLOOD"):
		return fmt.Errorf("telegram: api_id/api_hash 无效")
	case tgerr.Is(err, "PHONE_NUMBER_INVALID"):
		return fmt.Errorf("telegram: 手机号格式不正确（需带国家区号）")
	case tgerr.Is(err, "PHONE_NUMBER_BANNED"):
		return fmt.Errorf("telegram: 该手机号已被封禁")
	case tgerr.Is(err, "AUTH_KEY_UNREGISTERED"), tgerr.Is(err, "SESSION_REVOKED"):
		return fmt.Errorf("telegram: 登录已失效，请重新登录")
	}
	return err
}
