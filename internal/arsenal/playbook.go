package arsenal

// playbook - the working sequence of an investigation
var playbook = []Step{
	{
		Title: Text{"Record the starting facts", "Зафиксировать исходные данные"},
		Action: Text{
			"Write down the network, public address, transaction hash, time and the original source of the report.",
			"Записать сеть, публичный адрес, хеш транзакции, время и исходный источник сообщения.",
		},
		Module: ModCases,
	},
	{
		Title: Text{"Verify the operations", "Проверить операции"},
		Action: Text{
			"Break down the real transfers, assets, contracts and execution status.",
			"Разобрать реальные переводы, активы, контракты и статус исполнения.",
		},
		Module: ModInspector,
	},
	{
		Title: Text{"Build the route of funds", "Построить маршрут средств"},
		Action: Text{
			"Assemble the transfer graph. When funds change networks, check both the source and the destination operation.",
			"Собрать граф переводов. При переходе между сетями проверить исходную и целевую операции.",
		},
		Module: ModGraph,
	},
	{
		Title: Text{"Check external links", "Проверить внешние связи"},
		Action: Text{
			"Match observations against public posts and other permitted sources. Keep facts and hypotheses apart.",
			"Сопоставить наблюдения с публичными публикациями и другими разрешёнными источниками. Факты и гипотезы записывать раздельно.",
		},
		Module: ModIntel,
	},
	{
		Title: Text{"Preserve evidence and keep watch", "Сохранить доказательства и наблюдать"},
		Action: Text{
			"Save links and copies of materials, write up the conclusions, set alerts on the addresses of interest.",
			"Сохранить ссылки и копии материалов, оформить выводы, настроить уведомления по интересующим адресам.",
		},
		Module: ModMonitor,
	},
}
