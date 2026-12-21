## Page 1

ACME XG-2000 用户手册
ACME CONFIDENTIAL DRAFT
Page 1 of 5

## 1 产品概述

ACME XG-2000 系列是面向园区与分支出口的多业务网络设备，整机提供 24 个千兆电口、
4 个万兆光口与 2 个扩展插槽。设备出厂默认管理地址为 192.168.10.20，默认管理口令为
admin，首次登录后系统强制要求修改口令，新口令必须同时包含大写字母、小写字母与数字，
长度不得少于十二位，且不得与最近五次使用的口令重复。

管理平面与业务平面默认隔离，管理地址只能通过带外网口访问；如需从业务网段管理设备，
必须在安全策略中显式放通管理端口并限制来源地址，否则管理请求会被默认策略丢弃。
设备自带硬件加密卡，用于保护管理口令与审计日志，加密卡损坏时设备进入只读模式，
此时仍可转发业务流量，但无法修改配置，需要更换整机或返厂更换加密卡。

包装清单包含主机一台、电源模块两个、挂耳一套、接地线一根与保修卡一张。光模块与
业务线缆需单独采购，选型时请确认与端口速率匹配。设备重量约 6.5 千克，安装时请两人
配合抬举，避免单人操作导致设备跌落损坏。

ACME XG-2000 用户手册
ACME CONFIDENTIAL DRAFT
Page 1 of 5

## Page 2

ACME XG-2000 用户手册
ACME CONFIDENTIAL DRAFT
Page 2 of 5

## 2 硬件安装

设备采用 1U 机箱，前后风道必须保持通畅，机柜内相邻设备之间至少保留一个空位。
上电前确认电源模块数量与供电方式一致，双电源设备应分别接入两路独立供电，
避免单路掉电导致整机重启。机柜温度建议控制在十八到二十七摄氏度，湿度不超过
百分之七十，机房粉尘较多时应缩短风扇清洁周期。

光纤模块必须与光口速率匹配，万兆光口插入千兆模块时链路无法建立；插拔模块前
先关闭对应端口，避免光模块带电插拔损坏。接地线截面积不小于 6 平方毫米，
机箱接地电阻应小于 4 欧姆。多台设备共用一个机柜时，建议把电源模块分别安装在
机柜两侧的电源条上，便于单侧维护时不影响整机运行。

上架完成后执行一次断电重启测试，确认设备在冷启动状态下能正常加载配置并恢复转发。
若设备在冷启动后出现端口无法点亮的情况，请重新插拔光模块并检查端口的自适应设置，
必要时在维护窗口内升级固件到最新版本。

ACME XG-2000 用户手册
ACME CONFIDENTIAL DRAFT
Page 2 of 5

## Page 3

ACME XG-2000 用户手册
ACME CONFIDENTIAL DRAFT
Page 3 of 5

## 3 初始配置

设备上电后管理口默认开启 DHCP，若现场没有 DHCP 服务，可以使用串口登录并
手工配置管理地址。串口参数为 115200、8 位数据位、无校验、1 位停止位。
登录后执行 show interface brief 确认端口状态，所有未接线的端口应处于 down 状态，
接线端口的速率与双工模式应与对端一致，出现半双工告警时需要把两端固定为相同模式。

配置保存采用两阶段提交：先执行 commit 暂存，再执行 save 写入启动配置。若忘记
执行 save，设备重启后配置丢失。建议在变更前后各保存一次启动配置，并在管理端
登记变更编号。批量变更时可以先把配置下发到备份设备，验证通过后再下发到生产设备，
降低一次性误配置导致全网中断的风险。

设备的时钟应与机房时钟源保持同步，时间偏差超过五分钟会导致审计日志与告警时间错乱，
排查问题时难以对齐。建议配置两个可用的时间源，并定期检查同步状态。

ACME XG-2000 用户手册
ACME CONFIDENTIAL DRAFT
Page 3 of 5

## Page 4

ACME XG-2000 用户手册
ACME CONFIDENTIAL DRAFT
Page 4 of 5

## 4 故障处理

设备无法启动时先检查电源指示灯与风扇状态，指示灯为红色常亮表示硬件自检失败，
需要返厂维修。若指示灯正常但管理地址无法访问，尝试通过串口登录并检查管理口
是否被安全策略阻断，必要时在维护窗口中恢复出厂配置并重新导入备份。

链路抖动常见于光模块老化与光功率不足，可以使用 show interface transceiver 查看
收发光功率与温度，收光功率低于灵敏度时应更换模块或清洁光纤端面。链路持续错包时
先更换光纤跳线，再核对两端速率与流控配置，若错包仍不收敛，请联系供应商更换端口模块。

设备风扇转速异常升高时，检查进风口是否被线缆遮挡，并清理滤网积尘。温度告警持续存在
会触发降频保护，导致转发性能下降，处理完成后执行一次 show environment 确认各传感器
读数恢复正常。

ACME XG-2000 用户手册
ACME CONFIDENTIAL DRAFT
Page 4 of 5

## Page 5

ACME XG-2000 用户手册
ACME CONFIDENTIAL DRAFT
Page 5 of 5

## 5 Resetting the Device

To restore the device to factory settings, press and hold the reset button on the front
panel for ten seconds until the status LED blinks amber. The device reboots automatically
and clears all configuration, including management addresses and user accounts. Make sure
no maintenance window is in progress before you start the reset, because forwarding is
interrupted for several minutes while the device reboots and reloads the factory image.

After the reset completes, the management address returns to 192.168.10.20 and the
default credentials must be changed again. Back up the startup configuration before
performing a reset, because the operation cannot be undone. A backup taken from the
running configuration can be restored on the same firmware release without any manual
conversion, while backups from older releases must be verified on a spare unit first.

If the reset button is unreachable, you can also reset the device from the serial console
with the factory-reset command. The console session ends immediately after the command is
accepted, and the device keeps no log of the previous configuration. Collect the support
bundle before any reset so the vendor can still analyse the original failure.

ACME XG-2000 用户手册
ACME CONFIDENTIAL DRAFT
Page 5 of 5
