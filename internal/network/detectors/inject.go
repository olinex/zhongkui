package detectors

import (
	"zhongkuisec.com/zhongkui/internal/pkg/errors"
	"zhongkuisec.com/zhongkui/internal/pkg/s3"
)

// InjectObjectClients 为已静态注册的应用层探测器注入正文落库使用的 S3 客户端。
//
// 探测器的注册与依赖注入分离：注册在包 init 中完成、静态唯一且按构造不可能重复，
// 注入由组包层（TCP 流重组入口）在解析 S3 客户端后调用；重复注入无副作用（幂等），
// 内部以原子指针写入，调用方可安全地与并发解析并行使用。
func InjectObjectClients(client *s3.S3Client) error {
	httpDetector, ok := LookupAppProtocolDetector(AppHttp)
	if !ok {
		return errors.New("http detector is not registered")
	}
	httpDet, ok := httpDetector.(*HttpDetector)
	if !ok {
		return errors.New("registered http detector has unexpected type")
	}
	h2Detector, ok := LookupAppProtocolDetector(AppH2)
	if !ok {
		return errors.New("h2 detector is not registered")
	}
	h2, ok := h2Detector.(*H2Detector)
	if !ok {
		return errors.New("registered h2 detector has unexpected type")
	}
	httpDet.SetObjectClient(client)
	h2.SetObjectClient(client)
	return nil
}
