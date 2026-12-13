package part

type UNIVERSAL_ASR_TEXT struct {
	Cmd  string `json:"cmd"`
	Data struct {
		ChannelID int64  `json:"channel_id"`
		UID       int    `json:"uid"`
		Uname     string `json:"uname"`
		Sentences []struct {
			StartTime int    `json:"start_time"`
			EndTime   int    `json:"end_time"`
			Text      string `json:"text"`
			IsAppend  bool   `json:"is_append"`
		} `json:"sentences"`
	} `json:"data"`
}
