package rules

// Each input is prepared once by Go. Use lists for any order that matters.
// FromGo sorts string keys in maps. Displayed JSON follows the same order.
type object = map[string]any
type list = []any

type sample struct {
	id, label string
	input     object
}

type scenario struct {
	name, title, note string
	samples           []sample
}

func catalog() []scenario {
	return []scenario{
		{"ranking", "积分排名", "按积分、胜场降序排列。完全同分时保留首次出场顺序，观察数字字符串键的类型。", []sample{
			{"ties", "同分排名", object{"win_points": 3, "rounds": list{
				list{"07", 1, 1}, list{"7", 2, 0}, list{"B", 1, 3}, list{"07", 1, 0}, list{"A", 2, 0},
			}}},
			{"weight", "胜场加权", object{"win_points": 4, "rounds": list{
				list{"B", 1, 3}, list{"A", 2, 0}, list{"C", 1, 0}, list{"C", 1, 2},
			}}},
			{"empty", "空赛程", object{"win_points": 3, "rounds": list{}}},
		}},
		{"stream", "批次调度", "生成器逐项给出任务编号与占用量，调用方用 send 回传选择。超出容量的任务会跳过。", []sample{
			{"skip", "跳过大任务", object{"capacity": 9, "batches": list{
				list{list{"A", 4}, list{"B", 7}}, list{list{"C", 3}, list{"D", 2}},
			}}},
			{"gap", "空批次", object{"capacity": 5, "batches": list{
				list{}, list{list{"A", 5}}, list{}, list{list{"B", 1}},
			}}},
			{"full", "容量耗尽", object{"capacity": 0, "batches": list{list{list{"A", 1}, list{"B", 2}}}}},
		}},
		{"review", "内容审核", "枚举定义允许的状态迁移。无效事件会被记录，finally 保留每一步后的状态。", []sample{
			{"retry", "驳回再审", object{"start": "draft", "events": []string{"submit", "reject", "submit", "approve"}}},
			{"invalid", "非法操作", object{"start": "pending", "events": []string{"submit", "approve", "reject", "recall"}}},
			{"unknown", "未知状态", object{"start": "archived", "events": []string{"submit"}}},
		}},
		{"freight", "运费策略", "Go 提供分区首重价。PHP 通过接口、trait 和继承计算每件快递费。重量用克，金额用分。", []sample{
			{"local", "同城", object{"zone": "local", "grams": []int{400, 1200, 2800}}},
			{"remote", "跨区临界值", object{"zone": "remote", "grams": []int{1000, 1001, 2000, 2001}}},
			{"unknown", "未知分区", object{"zone": "unknown", "grams": []int{800}}},
		}},
		{"build", "依赖解析", "递归遍历依赖图。引用参数记录当前路径和已完成的节点，共用组件只构建一次。", []sample{
			{"shared", "共享依赖", object{"target": "app", "deps": object{
				"app": []string{"api", "ui"}, "api": []string{"core"}, "ui": []string{"core"}, "core": list{},
			}}},
			{"cycle", "循环依赖", object{"target": "app", "deps": object{"app": []string{"api"}, "api": []string{"app"}}}},
			{"missing", "缺失组件", object{"target": "ui", "deps": object{"ui": []string{"core"}}}},
		}},
		{"stock", "库存预留", "每单在数组副本上尝试扣减，所有明细成功才替换余额。后一行缺货时，前一行的扣减也会撤销。", []sample{
			{"rollback", "整单撤销", object{"initial": object{"A": 5, "B": 1}, "orders": list{
				list{"P1", list{list{"A", 4}, list{"B", 2}}}, list{"P2", list{list{"A", 5}}},
			}}},
			{"repeat", "重复商品", object{"initial": object{"A": 5}, "orders": list{
				list{"P1", list{list{"A", 2}, list{"A", 3}}}, list{"P2", list{list{"A", 1}}},
			}}},
			{"invalid", "异常明细", object{"initial": object{"A": 3}, "orders": list{
				list{"P1", list{list{"A", -1}}}, list{"P2", list{list{"X", 2}}},
			}}},
		}},
	}
}
