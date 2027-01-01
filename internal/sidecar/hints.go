package sidecar

// Hint is a local fallback for a host without translated error resources.
// It never interpolates free-form output or paths into a user-visible message.
func (p Problem) Hint() string {
	switch p.Code {
	case OK:
		return ""
	case StaleGeneration:
		return "实例或运行状态已变化，请刷新并重新核验当前实例。"
	case NotInstalled, MissingCore, WrongBinary, InvalidInstall, UnsafeInstall, InstallChanged, ChooseInstallation:
		return "请确认完整发行包的来源、平台与目录权限，再选择配套安装的 Throne 和 ThroneCore。"
	case Unsupported:
		return "需要 Throne " + MinimumThroneVersion + " 或更新的稳定版，请核对预检与运行版本是否一致。" + BaselineThroneVersion + " 为已验证基线。"
	case NotHeadless:
		return "请确认当前 Throne 实例已启用无界面模式。"
	case PortConflict, ListenFailed:
		return "请检查端口占用和监听权限。若管理端口冲突，请确认其他空闲回环端口后重新预检。"
	case InstanceConflict, OwnerUnknown, DataUnsafe:
		return "请核对运行用户和专用目录，确认其他实例已经退出。不要按进程名结束程序。"
	case Usage:
		return "请检查启动参数与 Throne 版本是否匹配，然后重新预检。"
	case Configuration:
		return "请通过受支持的设置入口修复配置，检查目录权限和监听地址后重新预检。"
	case Refused, Forbidden, KeyUnsafe, KeyInvalid, KeyMissing:
		return "请核对运行身份、权限、认证文件和协议版本。不要覆盖已有认证文件。"
	case StartupTimeout, NoAnswer, Unreachable, AddressMissing:
		return "请检查运行身份、目录和管理监听，再次检查当前实例。"
	case RestartLimit:
		return "已停止自动重启。请检查上次退出原因、核心和配置后手动重试。"
	case ShutdownTimeout:
		return "尚未确认进程退出。请保留窗口和实例锁，再次等待退出。"
	case DegradedState, CoreDown, CoreFault, ProfileStuck:
		return "请检查降级原因和核心状态，保留现有保护设置。"
	case Busy, APIStarting, HealthStarting, ListenRetrying, RestartRequested, Restarting, Exiting:
		return "请等待当前操作结束后刷新状态。"
	default:
		return "请查看诊断摘要，核对安装和运行状态。"
	}
}
