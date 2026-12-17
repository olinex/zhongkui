package provider

import (
	"github.com/samber/do/v2"

	"zhongkuisec.com/zhongkui/internal/domain/apitree/recognizer"
	"zhongkuisec.com/zhongkui/internal/pkg/config"
	"zhongkuisec.com/zhongkui/internal/pkg/errors"
	"zhongkuisec.com/zhongkui/internal/pkg/validator"
)

// extractApiRecognizerConfig 从 Viper 配置管理器中提取 API 识别运行时配置。
func extractApiRecognizerConfig(i do.Injector) (*recognizer.Config, error) {
	viper, err := InvokeViper(i)
	if err != nil {
		return nil, errors.WithStack(err)
	}
	return recognizer.ExtractConfig(viper, validator.Validate)
}

func newApiRecognizerProvider() do.Provider[*recognizer.Recognizer] {
	return func(i do.Injector) (*recognizer.Recognizer, error) {
		cfg, err := extractApiRecognizerConfig(i)
		if err != nil {
			return nil, errors.WithStack(err)
		}
		return recognizer.New(cfg), nil
	}
}

func newApiLearnerProvider() do.Provider[*recognizer.Learner] {
	return func(i do.Injector) (*recognizer.Learner, error) {
		if core, err := InvokeCoreDatabase(i); err != nil {
			return nil, errors.WithStack(err)
		} else if raw, err := InvokeRawDatabase(i); err != nil {
			return nil, errors.WithStack(err)
		} else if logger, err := InvokeDatabaseLogger(i); err != nil {
			return nil, errors.WithStack(err)
		} else if bus, err := InvokeHotSync(i); err != nil {
			return nil, errors.WithStack(err)
		} else if cfg, err := extractApiRecognizerConfig(i); err != nil {
			return nil, errors.WithStack(err)
		} else if engine, err := InvokeApiRecognizer(i); err != nil {
			return nil, errors.WithStack(err)
		} else {
			// 学习完成后的快照变更信号经统一配置变更总线发布，
			// 在线实例的收敛由总线绑定的 SnapshotRefresher.Reconcile 承担。
			return recognizer.NewLearner(core, raw, logger, cfg, engine, bus), nil
		}
	}
}

func newApiSnapshotRefresherProvider() do.Provider[*recognizer.SnapshotRefresher] {
	return func(i do.Injector) (*recognizer.SnapshotRefresher, error) {
		if core, err := InvokeCoreDatabase(i); err != nil {
			return nil, errors.WithStack(err)
		} else if logger, err := InvokeDatabaseLogger(i); err != nil {
			return nil, errors.WithStack(err)
		} else if client, err := InvokeEtcdClient(i); err != nil {
			return nil, errors.WithStack(err)
		} else if cfg, err := extractApiRecognizerConfig(i); err != nil {
			return nil, errors.WithStack(err)
		} else if engine, err := InvokeApiRecognizer(i); err != nil {
			return nil, errors.WithStack(err)
		} else {
			return recognizer.NewSnapshotRefresher(core, logger, cfg, engine, client), nil
		}
	}
}

// InjectApiRecognizer 向依赖注入器注册 API 识别器 provider。
func InjectApiRecognizer(i do.Injector) {
	do.Provide(i, newApiRecognizerProvider())
}

// InvokeApiRecognizer 从依赖注入器解析 API 识别器，错误交由调用方处理。
func InvokeApiRecognizer(i do.Injector) (*recognizer.Recognizer, error) {
	return do.Invoke[*recognizer.Recognizer](i)
}

// MustInvokeApiRecognizer 从依赖注入器解析 API 识别器，失败时 panic。
func MustInvokeApiRecognizer(i do.Injector) *recognizer.Recognizer {
	return do.MustInvoke[*recognizer.Recognizer](i)
}

// InjectApiLearner 向依赖注入器注册 API 树学习器 provider。
func InjectApiLearner(i do.Injector) {
	do.Provide(i, newApiLearnerProvider())
}

// InvokeApiLearner 从依赖注入器解析 API 树学习器，错误交由调用方处理。
func InvokeApiLearner(i do.Injector) (*recognizer.Learner, error) {
	return do.Invoke[*recognizer.Learner](i)
}

// MustInvokeApiLearner 从依赖注入器解析 API 树学习器，失败时 panic。
func MustInvokeApiLearner(i do.Injector) *recognizer.Learner {
	return do.MustInvoke[*recognizer.Learner](i)
}

// InjectApiSnapshotRefresher 向依赖注入器注册快照刷新器 provider。
func InjectApiSnapshotRefresher(i do.Injector) {
	do.Provide(i, newApiSnapshotRefresherProvider())
}

// InvokeApiSnapshotRefresher 从依赖注入器解析快照刷新器，错误交由调用方处理。
func InvokeApiSnapshotRefresher(i do.Injector) (*recognizer.SnapshotRefresher, error) {
	return do.Invoke[*recognizer.SnapshotRefresher](i)
}

// DescribeApiRecognizerConfig 返回 API 识别运行时配置项的元描述列表。
func DescribeApiRecognizerConfig() config.ConfigDescriptions {
	return recognizer.DescribeConfig()
}
