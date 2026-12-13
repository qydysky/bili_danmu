package Reply

import (
	"bytes"
	"compress/zlib"
	"context"
	"encoding/json"
	"fmt"
	"math"
	"strconv"
	"strings"
	"sync/atomic"
	"time"

	c "github.com/qydysky/bili_danmu/CV"
	F "github.com/qydysky/bili_danmu/F"
	replyFunc "github.com/qydysky/bili_danmu/Reply/F"
	"github.com/qydysky/bili_danmu/Reply/F/danmuReLiveTriger"
	"github.com/qydysky/bili_danmu/Reply/F/liveOver"
	"github.com/qydysky/bili_danmu/Reply/F/recStartEnd"
	ws_msg "github.com/qydysky/bili_danmu/Reply/ws_msg"
	send "github.com/qydysky/bili_danmu/Send"
	brotli "github.com/qydysky/brotli"
	funcCtrl "github.com/qydysky/part/funcCtrl"
	pool "github.com/qydysky/part/pool"
	pstrings "github.com/qydysky/part/strings"
	unsafe "github.com/qydysky/part/unsafe"
)

var reply_log = c.C.Log.Base(`Reply`)

// brotliDecoder
type brotliDecoder struct {
	inuse atomic.Bool
	i     *bytes.Reader
	d     *brotli.Reader
	o     *bytes.Buffer
}

func (t *brotliDecoder) Decode(b []byte, offset int) (buf []byte, err error) {
	t.inuse.Store(true)
	t.i.Reset(b[offset:])
	if err := t.d.Reset(t.i); err != nil {
		return nil, err
	}
	t.o.Reset()
	if _, err := t.o.ReadFrom(t.d); err != nil {
		return nil, err
	}
	return t.o.Bytes(), nil
}

var brotliDecoders = pool.New(pool.PoolFunc[brotliDecoder]{
	New: func() *brotliDecoder {
		t := new(brotliDecoder)
		t.i = bytes.NewReader(nil)
		t.d = brotli.NewReader(t.i)
		t.o = bytes.NewBuffer(nil)
		return t
	},
	InUse: func(bd *brotliDecoder) bool {
		return bd.inuse.Load()
	},
	Reuse: func(bd *brotliDecoder) *brotliDecoder { return bd },
	Pool: func(bd *brotliDecoder) *brotliDecoder {
		bd.inuse.Store(false)
		return bd
	},
}, 10)

// 返回数据分派
// 传入接受到的ws数据
// 判断进行解压，并对每个json对象进行分派
func Reply(common *c.Common, b []byte) {
	reply_log := reply_log.BaseAdd(`返回分派`)

	if len(b) <= c.WS_PACKAGE_HEADER_TOTAL_LENGTH {
		reply_log.W("包缺损")
		return
	}

	head := F.HeadChe(b[:c.WS_PACKAGE_HEADER_TOTAL_LENGTH])
	if int(head.PackL) > len(b) {
		reply_log.E("首包缺损")
		return
	}

	switch head.BodyV {
	case 1: // 心跳
	case c.WS_BODY_PROTOCOL_VERSION_NORMAL: // 无加密
	case c.WS_BODY_PROTOCOL_VERSION_DEFLATE: // DEFLATE
		readc, err := zlib.NewReader(bytes.NewReader(b[16:]))
		if err != nil {
			reply_log.E("解压错误")
			return
		}
		defer func() { _ = readc.Close() }()

		buf := bytes.NewBuffer(nil)
		if _, err := buf.ReadFrom(readc); err != nil {
			reply_log.E("解压错误")
			return
		}
		b = buf.Bytes()
	case c.WS_BODY_PROTOCOL_VERSION_BROTLI: // BROTLI
		decoder := brotliDecoders.Get()
		defer brotliDecoders.Put(decoder)
		var e error
		b, e = decoder.Decode(b, 16)
		if e != nil {
			reply_log.E("解压错误", e)
			return
		}
	default:
		reply_log.E("未知的编码方式", head.BodyV)
	}

	replyFS := replyF{common}
	defer replyFS.Lock()()

	replyFS.ReplyT = time.Now()

	for len(b) != 0 {
		head := F.HeadChe(b[:c.WS_PACKAGE_HEADER_TOTAL_LENGTH])
		if int(head.PackL) > len(b) {
			reply_log.E("包缺损")
			return
		}

		contain := b[c.WS_PACKAGE_HEADER_TOTAL_LENGTH:head.PackL]
		switch head.OpeaT {
		case c.WS_OP_MESSAGE:
			Msg(replyFS, contain)
			replyFunc.SaveToJson.Run2(func(i replyFunc.SaveToJsonI) {
				i.Write(&contain)
			})
		case c.WS_OP_HEARTBEAT_REPLY: //心跳响应
			Heart(replyFS, contain)
			return //忽略剩余内容 [object Object]
		default:
			reply_log.W("unknow reply", contain)
		}

		b = b[head.PackL:]
	}
}

// 所有的json对象处理子函数类
// 包含Msg和HeartBeat两大类
type replyF struct {
	*c.Common
}

type danmuReuseS struct {
	Cmd  string `json:"cmd"`
	Info []any  `json:"info"`
}

var danmuPool = pool.New(pool.PoolFunc[danmuReuseS]{
	New: func() (s *danmuReuseS) {
		s = new(danmuReuseS)
		return
	},
	Reuse: func(drs *danmuReuseS) *danmuReuseS {
		drs.Cmd = ""
		drs.Info = drs.Info[:0]
		return drs
	},
}, 100)

// 默认未识别Msg
func (t replyF) defaultMsg(s []byte) {
	msglog.BaseAdd("Unknow").W(unsafe.B2S(s))
}

// 排名变动
func (t replyF) rank_changed(s []byte) {
	msglog := msglog.BaseAdd("房")
	var j ws_msg.RANK_CHANGED
	if e := json.Unmarshal(s, &j); e != nil {
		msglog.E(e)
		return
	}

	if j.Data.Rank == 0 {
		return
	}

	var tmp = fmt.Sprintf("%s %d", j.Data.RankNameByType, j.Data.Rank)
	t.Note = tmp
	Gui_show(tmp, "0rank")
	replyFunc.TTS.Run2(func(t replyFunc.TTSI) {
		t.Deal("0rank", map[string]string{
			`{Area_name}`: j.Data.RankNameByType,
			`{Rank}`:      strconv.Itoa(j.Data.Rank),
		})
	})
	msglog.I(tmp)
}

// 房间全屏提示
func (t replyF) fullScreenMaskOpen(s []byte) {
	msglog := msglog.BaseAdd("房")
	var j ws_msg.FULL_SCREEN_MASK_OPEN
	if e := json.Unmarshal(s, &j); e != nil {
		msglog.E(e)
		return
	}
	Gui_show(j.Data.Title, `0room`)
	msglog.WF(j.Data.Title)
}

// 房间封禁提示
func (t replyF) room_lock(s []byte) {
	msglog := msglog.BaseAdd("房")
	var j ws_msg.ROOM_LOCK
	if e := json.Unmarshal(s, &j); e != nil {
		msglog.E(e)
		return
	}
	Gui_show(fmt.Sprintf("房间被封禁,解锁时间:%s", j.Expire), `0room`)
	msglog.WF("房间被封禁,解锁时间:%s", j.Expire)
}

// 荣耀等级提示
func (t replyF) wealth_notify(s []byte) {
	msglog := msglog.BaseAdd("房")
	var j ws_msg.WEALTH_NOTIFY
	if e := json.Unmarshal(s, &j); e != nil {
		msglog.E(e)
		return
	}
	Gui_show(fmt.Sprintf("当前荣耀等级 %d", j.Data.Info.Level), `0room`)
	msglog.IF("当前荣耀等级 %d", j.Data.Info.Level)
}

// 登录提示
func (t replyF) log_in_notice(s []byte) {
	msglog := msglog.BaseAdd("房")
	var j ws_msg.LOG_IN_NOTICE
	if e := json.Unmarshal(s, &j); e != nil {
		msglog.E(e)
		return
	}
	Gui_show(j.Data.NoticeMsg, `0room`)
	msglog.I(j.Data.NoticeMsg)
}

// 超管切直播
func (t replyF) cut_off(s []byte) {
	msglog := msglog.BaseAdd("房", "超管")
	var j ws_msg.CUT_OFF
	if e := json.Unmarshal(s, &j); e != nil {
		msglog.E(e)
		return
	}

	j.Msg = fmt.Sprint(j.Msg)

	//直播流服务弹幕
	SendStreamWs(&Danmu_item{
		auth:   "超管",
		border: true,
		color:  "#FF0000",
		msg:    j.Msg,
	})
	Gui_show(j.Msg, `0room`)
	msglog.I("超管切断了直播，理由:" + j.Msg)
}

// 大乱斗pk开始
func (t replyF) pk_lottery_start(s []byte) {
	msglog := msglog.BaseAdd("大乱斗")
	var j ws_msg.PK_LOTTERY_START
	if e := json.Unmarshal(s, &j); e != nil {
		msglog.E(e)
		return
	}
	Gui_show(j.Data.Title, `0room`)
	msglog.I(j.Data.Title)
}

// 连麦人状态
func (t replyF) voice_join_status(s []byte) {
	msglog := msglog.BaseAdd("连麦")
	var j ws_msg.VOICE_JOIN_STATUS
	if e := json.Unmarshal(s, &j); e != nil {
		msglog.E(e)
		return
	}
	if j.Data.UserName == `` {
		return
	}

	Gui_show(`连麦中:`+j.Data.UserName, `0room`)
	msglog.I(`连麦中:`, j.Data.UserName)
}

// 连麦语音转文字
func (t replyF) universal_asr_text(s []byte) {
	msglog := msglog.BaseAdd("连麦")
	var j ws_msg.UNIVERSAL_ASR_TEXT
	if e := json.Unmarshal(s, &j); e != nil {
		msglog.E(e)
		return
	}
	for _, v := range j.Data.Sentences {
		msglog.I(j.Data.Uname, `:`, v.Text)
	}
}

// 连麦等待
func (t replyF) voice_join_room_count_info(s []byte) {
	msglog := msglog.BaseAdd("连麦")
	var j ws_msg.VOICE_JOIN_ROOM_COUNT_INFO
	if e := json.Unmarshal(s, &j); e != nil {
		msglog.E(e)
		return
	}
	Gui_show(`连麦等待:`+strconv.Itoa(j.Data.ApplyCount), `0room`)
	msglog.I(`连麦等待人数`, j.Data.ApplyCount)
}

// 大乱斗pk状态
func (t replyF) pk_battle_process_new(s []byte) {
	msglog := msglog.BaseAdd("大乱斗")
	var j ws_msg.PK_BATTLE_PROCESS_NEW
	if e := json.Unmarshal(s, &j); e != nil {
		msglog.E(e)
		return
	}
	if diff := j.Data.InitInfo.Votes - j.Data.MatchInfo.Votes; diff < 0 {
		Gui_show(`大乱斗落后`, strconv.Itoa(diff), `0room`)
		msglog.I(`大乱斗落后`, diff)
	}
}

// msg-特别礼物
func (t replyF) vtr_gift_lottery(s []byte) {
	msglog := msglog.BaseAdd("特别礼物")
	var j ws_msg.VTR_GIFT_LOTTERY
	if e := json.Unmarshal(s, &j); e != nil {
		msglog.E(e)
		return
	}
	{ //语言tts
		replyFunc.TTS.Run2(func(t replyFunc.TTSI) {
			t.Deal("0room", map[string]string{
				`{msg}`: j.Data.InteractMsg,
			})
		})
	}
	Gui_show(j.Data.InteractMsg, `0room`)
	msglog.I(j.Data.InteractMsg)
}

// msg-直播间进入信息，此处用来提示关注
func (t replyF) interact_word(s []byte) {
	J := struct {
		Data struct {
			Pb      string `json:"pb"`
			MsgType int    `json:"msg_type" pd:"5"`
			Uname   string `json:"uname" pd:"2"`
		} `json:"data"`
	}{}
	if e := json.Unmarshal(s, &J); e != nil {
		return
	}
	if e := F.UnmarshalBase64S(J.Data.Pb, &(J.Data)); e != nil {
		return
	}
	if J.Data.MsgType < 2 {
		return
	} //关注时为2,进入时为1
	{ //语言tts
		replyFunc.TTS.Run2(func(t replyFunc.TTSI) {
			t.Deal("0follow", map[string]string{
				`{msg}`: fmt.Sprint(J.Data.Uname + `关注了直播间`),
			})
		})
	}
	Gui_show(J.Data.Uname+`关注了直播间`, `0follow`)
	msglog.BaseAdd("房").LShow(false).I(J.Data.Uname + `关注了直播间`)
}

// Msg-天选之人开始
func (t replyF) anchor_lot_start(s []byte) {
	J := struct {
		Data struct {
			AwardName any `json:"award_name"`
		} `json:"data"`
	}{}

	var sh = []any{">天选"}
	if J.Data.AwardName != nil {
		sh = append(sh, J.Data.AwardName, "开始")
	}

	fmt.Println(sh...)
	Gui_show(Itos(sh), `0tianxuan`)

	msglog.BaseAdd("房").LShow(false).I(sh...)
}

// Msg-天选之人结束
func (t replyF) anchor_lot_award(s []byte) {
	J := struct {
		Data struct {
			AwardName  any `json:"award_name"`
			AwardUsers []struct {
				Uname string `json:"uname"`
				Uid   int    `json:"uid"`
			} `json:"award_users"`
		} `json:"data"`
	}{}

	var sh = []interface{}{">天选"}

	if J.Data.AwardName != nil {
		sh = append(sh, J.Data.AwardName, "获奖[")
	}
	if J.Data.AwardUsers != nil {
		for _, v := range J.Data.AwardUsers {
			if v.Uname != "" && v.Uid != 0 {
				sh = append(sh, v.Uname, "(", v.Uid, ")")
			}
		}
	}
	sh = append(sh, "]")
	fmt.Println(sh...)
	Gui_show(Itos(sh), `0tianxuan`)

	msglog.BaseAdd("房").LShow(false).I(sh...)
}

// Msg-在线人数ONLINE_RANK_COUNT
func (t replyF) OnlineRankCount(s []byte) {
	j := struct {
		Data struct {
			Count       int `json:"count"`
			OnlineCount int `json:"online_count"`
		} `json:"data"`
	}{}

	if e := json.Unmarshal(s, &j); e != nil {
		msglog.BaseAdd("房", "在线人数").E(e)
		return
	}

	if j.Data.OnlineCount != 0 {
		t.Common.OnlineNum = j.Data.OnlineCount
	} else if j.Data.Count != 0 {
		t.Common.OnlineNum = j.Data.Count
	}
	t.Common.OnlineNumUpdated = time.Now()
}

// msg-通常是大航海购买续费
func (t replyF) user_toast_msg(s []byte) {
	msglog := msglog.BaseAdd("礼", "大航海")

	var j ws_msg.USER_TOAST_MSG
	if e := json.Unmarshal(s, &j); e != nil {
		msglog.E(e)
		return
	}

	username := j.Data.Username
	op_type := j.Data.OpType
	uid := j.Data.UID
	role_name := j.Data.RoleName
	num := j.Data.Num
	unit := j.Data.Unit
	// target_guard_count := j.Data.target_guard_count
	price := j.Data.Price

	var sh []interface{}
	var sh_log []interface{}

	if username != "" {
		sh = append(sh, username)
	}
	op_name := ""
	switch op_type {
	case 1:
		op_name = `购买`
		sh = append(sh, "购买了")
	case 2:
		op_name = `续费`
		sh = append(sh, "续费了")
	case 3:
		op_name = `自动续费`
		sh = append(sh, "自动续费了")
	default:
		msglog.W(s)
		sh = append(sh, op_type)
	}
	if num != 0 {
		sh = append(sh, num, "个")
	}
	if unit != "" {
		sh = append(sh, unit)
	}
	if role_name != "" {
		sh = append(sh, role_name)
	}
	if price != 0 {
		sh_log = append(sh, fmt.Sprintf("￥%d", price/1000)) //不在界面显示价格
		t.Danmu_Main_mq.Push_tag(`c.Rev_add`, struct {
			Roomid int
			Rev    float64
		}{
			Roomid: t.Roomid,
			Rev:    float64(price) / 1000,
		})
	}
	{ //语言tts
		replyFunc.TTS.Run2(func(t replyFunc.TTSI) {
			t.Deal("0buyguide", map[string]string{
				`{username}`:  username,
				`{op_name}`:   op_name,
				`{role_name}`: role_name,
				`{num}`:       strconv.Itoa(num),
				`{unit}`:      unit,
			})
		})
	}
	{ //额外 ass 私信
		t.Danmu_Main_mq.PushSign(`guard_update`) //使用连续付费的新舰长无法区分，刷新舰长数
		if msg := t.K_v.LoadV(`上舰私信`).(string); uid != 0 && msg != "" {
			t.Danmu_Main_mq.Push_tag(`pm`, send.Pm_item{
				Uid: uid,
				Msg: msg,
			}) //上舰私信
		}
		if msg, uid := t.K_v.LoadV(`上舰私信(额外)`).(string), t.K_v.LoadV(`额外私信对象`).(float64); uid != 0 && msg != "" {
			t.Danmu_Main_mq.Push_tag(`pm`, send.Pm_item{
				Uid: int(uid),
				Msg: msg,
			}) //上舰私信-对额外
		}
	}
	fmt.Println("\n====")
	fmt.Println(sh...)
	fmt.Print("====\n\n")

	// Gui_show("\n====")
	Gui_show(Itos(sh), "0buyguide")
	// Gui_show("====\n")

	msglog.LShow(false).I(sh_log...)
}

// HeartBeat-心跳用来传递人气值
var (
	cuRoom        int
	renqi_last    int
	renqi_old     int
	watched_old   float64
	onlinenum_old int
	renqi_l       float64
	watched_l     float64
	onlinenum_l   float64
)

func (t replyF) heartbeat(s int) {
	if v, ok := t.K_v.LoadV("下播后不记录人气观看人数").(bool); ok && v && !t.Liveing {
		return
	}
	t.Danmu_Main_mq.Push_tag(`c.Renqi`, struct {
		Roomid int
		Renqi  int
	}{
		Roomid: t.Roomid,
		Renqi:  s,
	}) //使用连续付费的新舰长无法区分，刷新舰长数
	if s == 1 {
		return
	} //人气为1,不输出
	if t.Roomid != cuRoom {
		cuRoom = t.Roomid
		renqi_last = 0
		renqi_old = 0
		watched_old = 0
		onlinenum_old = 0
		renqi_l = 0
		watched_l = 0
		onlinenum_l = 0
	}
	if renqi_last != s {
		var (
			tmp         string
			watchPerMin float64
			tmp1        string
			tmp2        string
		)
		if time.Since(t.Live_Start_Time) > time.Minute {
			watchPerMin = float64(t.Watched) / float64(time.Since(t.Live_Start_Time)/time.Minute)
		}
		if renqi_old != 0 {
			renqi_l = (renqi_l + 100*float64(s-renqi_old)/float64(renqi_old)) / 2
			if renqi_l > 0 {
				tmp = `+`
			} else if renqi_l == 0 {
				tmp = `=`
			}
			tmp += fmt.Sprintf("%.1f%%", renqi_l)
			tmp = `(` + tmp + `)`
		} else {
			tmp = "(=0.0%)"
		}
		if watched_old != 0 {
			watched_l = (watched_l + 100*float64(watchPerMin-watched_old)/float64(watched_old)) / 2
			if watched_l > 0 {
				tmp1 = `+`
			} else if watched_l == 0 {
				tmp1 = `=`
			}
			tmp1 += fmt.Sprintf("%.1f%%", watched_l)
			tmp1 = `(` + tmp1 + `)`
		} else {
			tmp1 = "(=0.0%)"
		}
		if onlinenum_old != 0 {
			onlinenum_l = (onlinenum_l + 100*float64(t.OnlineNum-onlinenum_old)/float64(onlinenum_old)) / 2
			if onlinenum_l > 0 {
				tmp2 = `+`
			} else if onlinenum_l == 0 {
				tmp2 = `=`
			}
			tmp2 += fmt.Sprintf("%.1f%%", onlinenum_l)
			tmp2 = `(` + tmp2 + `)`
		} else {
			tmp2 = "(=0.0%)"
		}
		fmt.Printf("+----\n|当前人气:%s%d\n|平均观看:%s%d\n|在线人数:%s%d\n+----\n", tmp, s, tmp1, int(watchPerMin), tmp2, t.OnlineNum)
		renqi_old = s
		watched_old = watchPerMin
		onlinenum_old = t.OnlineNum
	}
	renqi_last = s
	reply_log.BaseAdd(`人气`).LShow(false).I("当前人气", s)
}

// Msg-房间特殊活动
func (t replyF) win_activity(s []byte) {
	J := struct {
		Data struct {
			Title any `json:"title"`
		} `json:"data"`
	}{}
	if e := json.Unmarshal(s, &J); e != nil {
		return
	}
	fmt.Println("活动", J.Data.Title, "已开启")
	msglog.BaseAdd("房").LShow(false).I("活动", J.Data.Title, "已开启")
}

// Msg-观看人数
func (t replyF) watched_change(s []byte) {
	if v, ok := t.K_v.LoadV("下播后不记录人气观看人数").(bool); ok && v && !t.Liveing {
		return
	}
	var data ws_msg.WATCHED_CHANGE
	_ = json.Unmarshal(s, &data)
	// fmt.Printf("\t观看人数:%d\n", watched)
	if data.Data.Num == t.Watched {
		return
	}
	// fmt.Printf("\t观看人数:%d\n", data.Data.Num)
	t.Watched = data.Data.Num
	var pperm = float64(t.Watched) / float64(time.Since(t.Live_Start_Time)/time.Minute)
	if math.IsInf(pperm, 0) || math.IsNaN(pperm) {
		pperm = 0
	}
	msglog.BaseAdd("房").LShow(false).IF("观看人数 %d avg:%.1f人/分", data.Data.Num, pperm)
}

// Msg-特殊礼物，当前仅观察到节奏风暴
// func (t replyF) special_gift(s string) {

// 	content := p.Json().GetValFromS(s, "data.39.content")
// 	action := p.Json().GetValFromS(s, "data.39.action")

// 	var sh []interface{}

// 	if action != nil && action.(string) == "end" {
// 		return
// 	}
// 	if content != nil {
// 		sh = append(sh, "节奏风暴", content)
// 	}
// 	{ //额外
// 		Assf(fmt.Sprintln(sh...))
// 	}
// 	fmt.Println("\n====")
// 	fmt.Println(sh...)
// 	fmt.Print("====\n\n")

// 	// Gui_show("\n====")
// 	Gui_show(Itos(sh), "0jiezou")
// 	// Gui_show("====\n")

// 	msglog.BaseAdd("礼", "节奏风暴").LShow(false).I(sh...)
// }

var roomChangeFC funcCtrl.FlashFunc

// Msg-房间信息改变，标题等
func (t replyF) room_change(s []byte) {
	var type_item ws_msg.ROOM_CHANGE

	if e := json.Unmarshal(s, &type_item); e != nil {
		msglog.E(e)
	}

	// 切换分区
	if t.AreaID != type_item.Data.AreaID {
		t.AreaID = type_item.Data.AreaID
		t.ParentAreaID = type_item.Data.ParentAreaID
		var sh = []any{"分区改变", type_item.Data.AreaName}
		Gui_show(Itos(sh), "0room")
		msglog.BaseAdd("房").I(sh...)
		return
	}

	setTitle := StreamOCut(t.Roomid)

	// 标题改变
	if oldTitle := t.Title; oldTitle != type_item.Data.Title {
		t.Title = type_item.Data.Title
		setTitle(t.Title)
		var sh = []any{"标题改变", t.Title}
		Gui_show(Itos(sh), "0room")
		msglog.BaseAdd("房").I(sh...)

		go replyFunc.RoomSignal.Run2(func(inter replyFunc.RoomSignalI) {
			if e := inter.FiliterRoomId(t.K_v.LoadV("指定房间回调"), t.Roomid).TitleChange(oldTitle, type_item.Data.Title); e != nil {
				msglog.BaseAdd("房").W(e)
			}
		})

	} else {
		// 直播间标题引入审核机制，触发审核时会接收到一个roomchange但标题不变
		tryS := 900.0
		if v, ok := t.K_v.LoadV("标题修改检测s").(float64); ok && v > tryS {
			tryS = v
		}

		ctx, cancle := context.WithTimeout(context.Background(), time.Second*time.Duration(tryS))
		roomChangeFC.FlashWithCallback(cancle)

		go func(ctx context.Context, roomid int, title string) {
			var (
				loopRoomId = roomid
				loopTitle  = title
			)
			for loopRoomId == roomid {
				select {
				case <-ctx.Done():
					msglog.BaseAdd("房").W(`指定时长内标题未修改，可能需要调大标题修改检测s`)
					return
				case <-time.After(time.Second * 30):
					{
						ulock := t.RLock()
						loopRoomId = t.Roomid
						loopTitle = t.Title
						ulock()
					}
					// 切换房间 or 循环外标题改变
					if loopRoomId != roomid || loopTitle != title {
						return
					} else {
						F.Api.Get(t.Common, `Title`)
						{
							ulock := t.RLock()
							loopRoomId = t.Roomid
							loopTitle = t.Title
							ulock()
						}
						if loopRoomId == roomid && loopTitle != title {
							setTitle(loopTitle)
							var sh = []any{"标题改变", loopTitle}
							Gui_show(Itos(sh), "0room")
							msglog.BaseAdd("房").I(sh...)

							go replyFunc.RoomSignal.Run2(func(inter replyFunc.RoomSignalI) {
								if e := inter.FiliterRoomId(t.K_v.LoadV("指定房间回调"), loopRoomId).TitleChange(title, loopTitle); e != nil {
									msglog.BaseAdd("房").W(e)
								}
							})

							return
						}
					}
				}
			}
		}(ctx, t.Roomid, t.Title)
	}
}

// Msg-超管警告
func (t replyF) warning(s []byte) {
	var type_item ws_msg.WARNING

	if e := json.Unmarshal(s, &type_item); e != nil {
		msglog.E(e)
	}

	var s1, _ = pstrings.UnescapeUnicode(type_item.Msg)

	Gui_show(s1, "0room")

	msglog.BaseAdd("房", "超管").I(s1)
}

// Msg-为主播点赞了
func (t replyF) like_info_v3_click(s []byte) {
	var type_item ws_msg.LIKE_INFO_V3_CLICK

	if e := json.Unmarshal(s, &type_item); e != nil {
		msglog.E(e)
	}

	Gui_show(type_item.Data.Uname+type_item.Data.LikeText, "0room")

	msglog.BaseAdd("房").I(type_item.Data.Uname + type_item.Data.LikeText)
}

// Msg-小提示窗口
func (t replyF) little_tips(s []byte) {
	var type_item ws_msg.LITTLE_TIPS

	if e := json.Unmarshal(s, &type_item); e != nil {
		msglog.E(e)
	}

	Gui_show(type_item.Data.Msg, "0room")

	msglog.BaseAdd("房").I(type_item.Data.Msg)
}

// Msg-人气排名
// func (t replyF) popular_rank_changed(s string) {
// 	var type_item ws_msg.POPULAR_RANK_CHANGED

// 	if e := json.Unmarshal(s, &type_item); e != nil {
// 		msglog.E(e)
// 	}
// 	s = fmt.Sprintf("人气排行 %d", type_item.Data.Rank)

// 	Gui_show(s, "0room")

// 	msglog.BaseAdd("房").I(s)
// }

// Msg-开始了视频连线
func (t replyF) video_connection_join_start(s []byte) {
	msglog := msglog.BaseAdd("房").LShow(false)

	var j ws_msg.VIDEO_CONNECTION_JOIN_START
	if e := json.Unmarshal(s, &j); e != nil {
		msglog.E(e)
	}

	var tmp = `开始了与` + j.Data.InvitedUname + `的视频连线`

	Gui_show(tmp, "0room")

	msglog.BaseAdd("房").I(tmp)
}

// Msg-结束了视频连线
func (t replyF) video_connection_join_end(s []byte) {
	msglog := msglog.BaseAdd("房").LShow(false)

	var j ws_msg.VIDEO_CONNECTION_JOIN_END
	if e := json.Unmarshal(s, &j); e != nil {
		msglog.E(e)
	}

	var tmp = j.Data.Toast

	Gui_show(tmp, "0room")

	msglog.BaseAdd("房").I(tmp)
}

// Msg-视频连线状态改变
func (t replyF) video_connection_msg(s []byte) {
	msglog := msglog.BaseAdd("房").LShow(false)

	var j ws_msg.VIDEO_CONNECTION_MSG
	if e := json.Unmarshal(s, &j); e != nil {
		msglog.E(e)
	}

	var tmp = j.Data.Toast

	Gui_show(tmp, "0room")

	msglog.BaseAdd("房").I(tmp)
}

// Msg-活动标题改变v2
func (t replyF) activity_banner_change_v2(s []byte) {
	msglog := msglog.BaseAdd("房").LShow(false)

	var j ws_msg.ACTIVITY_BANNER_CHANGE_V2
	if e := json.Unmarshal(s, &j); e != nil {
		msglog.E(e)
	}

	if len(j.Data.List) == 0 {
		return
	}

	var tmp = `修改了活动标题 ` + j.Data.List[0].ActivityTitle

	Gui_show(tmp, "0room")

	msglog.BaseAdd("房").I(tmp)
}

// Msg-礼物处理
func (t replyF) send_gift(s []byte) {
	msglog := msglog.BaseAdd("礼").LShow(false)

	var j ws_msg.SEND_GIFT
	if e := json.Unmarshal(s, &j); e != nil {
		msglog.E(e)
	}

	//忽略银瓜子
	if j.Data.CoinType == "silver" {
		return
	}

	num := j.Data.Num
	uname := j.Data.Uname
	action := j.Data.Action
	giftName := j.Data.Giftname
	total_coin := j.Data.TotalCoin

	var sh []interface{}
	var sh_log []interface{}
	var allprice float64

	sh = append(sh, uname)
	sh = append(sh, action)
	sh = append(sh, num, "个")
	sh = append(sh, giftName)

	if total_coin != 0 {
		allprice = float64(total_coin) / 1000
		sh_log = append(sh, fmt.Sprintf("￥%.1f", allprice)) //不在界面显示价格
		t.Danmu_Main_mq.Push_tag(`c.Rev_add`, struct {
			Roomid int
			Rev    float64
		}{
			Roomid: t.Roomid,
			Rev:    allprice,
		})
	}

	if len(sh) == 0 {
		return
	}

	//小于设定
	{
		var tmp = 20.0
		if v, ok := t.K_v.Load(`弹幕_礼物金额显示阈值`); ok {
			tmp = v.(float64)
		}
		if allprice < tmp {
			msglog.T(sh_log...)
			return
		}
		msglog.I(sh_log...)
	}

	{ //语言tts
		replyFunc.TTS.Run2(func(t replyFunc.TTSI) {
			t.Deal("0gift", map[string]string{
				`{num}`:      strconv.Itoa(num),
				`{uname}`:    uname,
				`{action}`:   action,
				`{giftName}`: giftName,
			})
		})
	}
	fmt.Println("\n====")
	fmt.Println(sh...)
	fmt.Print("====\n\n")

	// Gui_show("\n====")
	Gui_show(Itos(sh), "0gift")
	// Gui_show("====\n")
}

func (t replyF) send_gift_v2(s []byte) {
	msglog := msglog.BaseAdd("礼").LShow(false)

	var j ws_msg.SEND_GIFT_V2
	if e := json.Unmarshal(s, &j); e != nil {
		msglog.E(e)
		return
	} else if e := F.UnmarshalBase64S(j.Data.Pb, &j.Data.PbS); e != nil {
		msglog.E(e)
		return
	}

	for _, v := range j.Data.PbS.GiftList {
		//忽略银瓜子
		if v.CoinType == "silver" {
			return
		}

		num := v.Num
		uname := j.Data.PbS.Uname
		action := v.Action
		giftName := v.GiftName
		total_coin := v.TotalCoin

		var sh = []any{uname, action, num, "个", giftName}
		var sh_log []any
		var allprice float64

		if total_coin != 0 {
			allprice = float64(total_coin) / 1000
			sh_log = append(sh, fmt.Sprintf("￥%.1f", allprice)) //不在界面显示价格
			t.Danmu_Main_mq.Push_tag(`c.Rev_add`, struct {
				Roomid int
				Rev    float64
			}{
				Roomid: t.Roomid,
				Rev:    allprice,
			})
		}

		if len(sh) == 0 {
			return
		}

		//小于设定
		{
			var tmp = 20.0
			if v, ok := t.K_v.Load(`弹幕_礼物金额显示阈值`); ok {
				tmp = v.(float64)
			}
			if allprice < tmp {
				msglog.T(sh_log...)
				return
			}
			msglog.I(sh_log...)
		}

		{ //语言tts
			replyFunc.TTS.Run2(func(t replyFunc.TTSI) {
				t.Deal("0gift", map[string]string{
					`{num}`:      strconv.Itoa(num),
					`{uname}`:    uname,
					`{action}`:   action,
					`{giftName}`: giftName,
				})
			})
		}
		fmt.Println("\n====")
		fmt.Println(sh...)
		fmt.Print("====\n\n")

		// Gui_show("\n====")
		Gui_show(Itos(sh), "0gift")
		// Gui_show("====\n")
	}
}

// Msg-房间封禁信息
func (t replyF) room_block_msg(s []byte) {

	J := struct {
		Uname string `json:"uname"`
	}{}
	if e := json.Unmarshal(s, &J); e != nil {
		return
	}

	Gui_show(Itos([]interface{}{"用户", J.Uname, "已被封禁"}), "0room")
	fmt.Println("用户", J.Uname, "已被封禁")
	msglog.BaseAdd("封").LShow(false).I("用户", J.Uname, "已被封禁")
}

// Msg-房间准备信息，通常出现在下播而不出现在开播
func (t replyF) preparing(s []byte) {
	msglog := msglog.BaseAdd("房", "下播")

	var type_item ws_msg.PREPARING
	if err := json.Unmarshal(s, &type_item); err != nil {
		msglog.E(err)
		return
	} else if t.Liveing {
		t.Liveing = false
		{ //附加功能 savestream结束
			// 停止此房间录制, 异步避免长时间持有锁
			go func(roomId int, _ error) {
				StreamOStop(roomId)
				replyFunc.RoomSignal.Run2(func(inter replyFunc.RoomSignalI) {
					if e := inter.FiliterRoomId(t.K_v.LoadV(`指定房间回调`), roomId).Fin(); e != nil {
						msglog.W("房间", type_item.Roomid, e)
					}
				})
			}(strconv.Atoi(type_item.Roomid))
			// 下播总结
			if _, e := liveOver.Sumup.Run(context.Background(), t.Common); e != nil {
				msglog.E(e)
			}
		}
		Gui_show("房间", type_item.Roomid, "下播了", "0room")
		msglog.I("房间", type_item.Roomid, "下播了")
	}
}

// Msg-房间开播信息
func (t replyF) live(s []byte) {
	msglog := msglog.BaseAdd("房", "开播")

	var type_item ws_msg.LIVE
	if err := json.Unmarshal(s, &type_item); err != nil {
		msglog.E(err)
		return
	} else if !t.Liveing {
		{ //附加功能 obs录播
			// Obsf(true)
			// Obs_R(true)
		}
		{
			t.Rev = 0.0                    //营收
			t.TotalViewMin = 0.0           //观时
			t.Liveing = true               //直播i标志
			t.Live_Start_Time = time.Now() //开播h时间
		}
		//开始录制
		go func() {
			if v, ok := t.K_v.LoadV(`仅保存当前直播间流`).(bool); ok && v {
				StreamOStopOther(t.Roomid) //停止其他房间录制
			}
			if _, e := recStartEnd.RecStartCheck.Run(context.Background(), t.Common); e == nil {
				if !StreamOStatus(t.Roomid) {
					StreamOStart(t.Roomid)
				}
			} else {
				msglog.W("房间", type_item.Roomid, e)
			}
			//有时不返回弹幕 开播刷新弹幕
			t.Danmu_Main_mq.PushSign(`flash_room`)
			go replyFunc.RoomSignal.Run2(func(inter replyFunc.RoomSignalI) {
				if e := inter.FiliterRoomId(t.K_v.LoadV(`指定房间回调`), type_item.Roomid).Begin(); e != nil {
					msglog.W("房间", type_item.Roomid, e)
				}
			})
		}()

		Gui_show(Itos([]any{"房间", type_item.Roomid, "开播了"}), "0room")
		msglog.I("房间", type_item.Roomid, "开播了")
	}
}

// Msg-超级留言处理
var sc_buf = make(map[int]struct{})

func (t replyF) super_chat_message(s []byte) {
	msglog := msglog.BaseAdd("礼", "SC")

	var j ws_msg.SUPER_CHAT_MESSAGE
	if e := json.Unmarshal(s, &j); e != nil {
		msglog.E(e)
	}

	id := j.Data.ID
	if id != 0 {
		if _, ok := sc_buf[id]; ok {
			return
		}
		if len(sc_buf) >= 10 {
			for k := range sc_buf {
				delete(sc_buf, k)
				break
			}
			{ //copy map
				tmp := make(map[int]struct{})
				for k, v := range sc_buf {
					tmp[k] = v
				}
				sc_buf = tmp
			}
		}
		sc_buf[id] = struct{}{}
	}
	uname := j.Data.UserInfo.Uname
	price := j.Data.Price
	message := j.Data.Message

	var sh = []interface{}{"SC: "}

	sh = append(sh, uname)
	logg := sh
	if price != 0 {
		sh = append(sh, "\n") //界面不显示价格
		logg = append(logg, fmt.Sprintf("￥%d", price))
		t.Danmu_Main_mq.Push_tag(`c.Rev_add`, struct {
			Roomid int
			Rev    float64
		}{
			Roomid: t.Roomid,
			Rev:    float64(price),
		})
	}
	fmt.Println("====")
	fmt.Println(sh...)
	if message != "" {
		fmt.Println(message)
		sh = append(sh, message)
		logg = append(logg, message)
	}
	{ //语言tts
		replyFunc.TTS.Run2(func(t replyFunc.TTSI) {
			t.Deal("0superchat", map[string]string{
				`{uname}`:   uname,
				`{price}`:   strconv.Itoa(price),
				`{message}`: message,
			})
		})
	}
	fmt.Print("====\n")

	{ //额外
		Gui_show(Itos(sh), "0superchat")
		//直播流服务弹幕
		SendStreamWs(&Danmu_item{
			auth:   uname,
			border: true,
			color:  "#FF0000",
			msg:    "SC: " + message,
		})
	}
	msglog.LShow(false).I(logg...)
}

// Msg-热门榜获得v2
func (t replyF) hot_rank_settlement_v2(s []byte) {
	msglog := msglog.BaseAdd("房")

	var type_item ws_msg.HOT_RANK_SETTLEMENT_V2
	if e := json.Unmarshal(s, &type_item); e != nil {
		msglog.E(e)
	}
	var tmp = `获得:`
	if type_item.Data.AreaName != `` {
		tmp += type_item.Data.AreaName + " 第"
	}
	if type_item.Data.Rank != 0 {
		tmp += strconv.Itoa(type_item.Data.Rank)
	}
	Gui_show(tmp, "0rank")
	replyFunc.TTS.Run2(func(t replyFunc.TTSI) {
		t.Deal("0rank", map[string]string{
			`{Area_name}`: type_item.Data.AreaName,
			`{Rank}`:      strconv.Itoa(type_item.Data.Rank),
		})
	})
	msglog.I("热门榜", tmp)
}

// Msg-老板打赏新礼物红包
func (t replyF) popularity_red_pocket_new(s []byte) {
	msglog := msglog.BaseAdd("礼", "礼物红包")

	var type_item ws_msg.POPULARITY_RED_POCKET_NEW
	if e := json.Unmarshal(s, &type_item); e != nil {
		msglog.E(e)
	}
	var tmp = type_item.Data.Uname + type_item.Data.Action + strconv.Itoa(type_item.Data.Num) + `个` + type_item.Data.GiftName
	Gui_show(tmp, "0gift")
	replyFunc.TTS.Run2(func(t replyFunc.TTSI) {
		t.Deal("0gift", map[string]string{
			`{num}`:      strconv.Itoa(type_item.Data.Num),
			`{uname}`:    type_item.Data.Uname,
			`{action}`:   type_item.Data.Action,
			`{giftName}`: type_item.Data.GiftName,
		})
	})
	msglog.I(tmp)
}

// Msg-老板打赏礼物红包
func (t replyF) popularity_red_pocket_start(s []byte) {
	msglog := msglog.BaseAdd("礼", "礼物红包")

	var type_item ws_msg.POPULARITY_RED_POCKET_START
	if e := json.Unmarshal(s, &type_item); e != nil {
		msglog.E(e)
	}
	var tmp = type_item.Data.SenderName + `送出了礼物红包`
	Gui_show(tmp, "0room")
	replyFunc.TTS.Run2(func(t replyFunc.TTSI) {
		t.Deal("0room", map[string]string{
			`{msg}`: tmp,
		})
	})
	msglog.I(tmp)
}

// Msg-小消息
func (t replyF) little_message_box(s []byte) {
	msglog := msglog.BaseAdd("系统")

	var type_item ws_msg.LITTLE_MESSAGE_BOX
	if e := json.Unmarshal(s, &type_item); e != nil {
		msglog.E(e)
	}
	if type_item.Data.Msg != `` {
		msglog.I(type_item.Data.Msg)
	}
}

// Msg-粉丝牌切换
func (t replyF) messagebox_user_medal_change(s []byte) {
	msglog := msglog.BaseAdd("房")

	var type_item ws_msg.MESSAGEBOX_USER_MEDAL_CHANGE
	if e := json.Unmarshal(s, &type_item); e != nil {
		msglog.E(e)
	}
	if type_item.Data.Medal_name != `` {
		msglog.I("粉丝牌切换至", type_item.Data.Medal_name, type_item.Data.Medal_level)
	}
}

// Msg-进入特效
func (t replyF) entry_effect(s []byte) {

	var res struct {
		Data struct {
			Copy_writing string `json:"copy_writing"`
		} `json:"data"`
	}
	if e := json.Unmarshal(s, &res); e != nil {
		msglog.E(e)
	}

	var username string
	op := strings.Index(res.Data.Copy_writing, ` <%`)
	ed := strings.Index(res.Data.Copy_writing, `%> `)
	if op != -1 && ed != -1 {
		username = res.Data.Copy_writing[op+3 : ed]
	}
	//处理特殊字符
	copy_writing := strings.ReplaceAll(res.Data.Copy_writing, `<%`, ``)
	copy_writing = strings.ReplaceAll(copy_writing, `%>`, ``)

	guard_name := ""
	img := "0default"
	if strings.Contains(copy_writing, `总督`) {
		guard_name = `总督`
		img = "0level1"
	} else if strings.Contains(copy_writing, `提督`) {
		guard_name = `提督`
		img = "0level2"
	} else if strings.Contains(copy_writing, `舰长`) {
		guard_name = `舰长`
		img = "0level3"
	}

	{ //语言tts
		replyFunc.TTS.Run2(func(t replyFunc.TTSI) {
			t.Deal(img, map[string]string{
				`{guard_name}`: guard_name,
				`{username}`:   username,
				`{msg}`:        copy_writing,
			})
		})
	}
	fmt.Print(">>> ")
	fmt.Println(copy_writing)
	Gui_show(copy_writing, img)

	msglog.BaseAdd("房").LShow(false).I(copy_writing)
}

// Msg-房间禁言
func (t replyF) roomsilent(s []byte) {
	msglog := msglog.BaseAdd("房")

	J := struct {
		Data struct {
			Level int `json:"level"`
		} `json:"data"`
	}{}
	if e := json.Unmarshal(s, &J); e != nil {
		return
	}

	if J.Data.Level == 0 {
		msglog.I("主播关闭了禁言")
	} else {
		msglog.I("主播开启了等级禁言:", J.Data.Level)
	}
}

// Msg-弹幕处理
type Danmu_item struct {
	msg      string
	color    string
	border   bool
	hasEmote bool
	mode     int
	auth     any
	hideAuth bool
	uid      string
	roomid   int //to avoid danmu show when room has changed
}

func (t replyF) danmu(s []byte) {
	j := danmuPool.Get()

	if e := json.Unmarshal(s, j); e != nil {
		msglog.E(e)
	}

	// infob := j.Info
	item := Danmu_item{}
	if v, ok := t.K_v.LoadV(`弹幕回放_隐藏发送人`).(bool); ok && v {
		item.hideAuth = true
	}
	if v, ok := t.K_v.LoadV(`弹幕回放_未登录时隐藏发送人`).(bool); ok && v && !t.IsLogin() {
		item.hideAuth = true
	}
	{
		//解析
		if len(j.Info) > 0 {
			item.msg, _ = j.Info[1].(string)
			item.msg = strings.TrimSpace(item.msg)
		}
		if i, ok := j.Info[0].([]any); ok {
			item.color = "#" + fmt.Sprintf("%x", F.Itob32(int32(i[3].(float64)))[1:])

			if v, ok := t.K_v.LoadV(`弹幕表情`).(bool); ok && v {
				replyFunc.DanmuEmotes.Run2(func(dei replyFunc.DanmuEmotesI) {
					_, e := dei.SaveEmote(context.Background(), replyFunc.DanmuEmotesS{Logg: msglog, Info: i, Msg: &item.msg})
					item.hasEmote = e == nil
					if e != nil && !dei.IsErrNoEmote(e) {
						msglog.BaseAdd("弹幕表情").E(e)
					}
				})
			}
		}
		if len(j.Info) > 1 {
			i, _ := j.Info[2].([]any)
			if len(i) > 0 {
				item.uid = strconv.Itoa(int(i[0].(float64)))
			}
			if len(i) > 1 {
				item.auth = i[1]
			}
		}
		item.roomid = t.Roomid
	}
	danmuPool.Put(j)

	danmulog := msglog.Base("弹").LShow(false)

	if v, ok := t.K_v.LoadV(`弹幕输出到日志`).(bool); !ok || !v {
		danmulog.LFile("")
		danmulog.LDB(nil, nil, "")
	}

	{ // 附加功能 弹幕机 封禁 弹幕合并
		// 弹幕统计
		replyFunc.DanmuCountPerMin.Run2(func(dcpmi replyFunc.DanmuCountPerMinI) {
			dcpmi.Do(item.roomid, item.msg, item.uid)
		})
		// 保存弹幕至db
		replyFunc.SaveDanmuToDB.Run2(func(sdtd replyFunc.SaveDanmuToDBI) {
			sdtd.Init(t.Common.K_v.LoadV(`保存弹幕至db`), msglog)
			sdtd.Danmu(item.msg, item.color, item.auth, item.uid, int64(item.roomid))
		})
		// 对指定弹幕重新录制
		_, _ = danmuReLiveTriger.Check.Run(context.Background(), danmuReLiveTriger.Danmu{Uid: item.uid, Msg: item.msg})
		// 语言tts 私信
		{
			if item.uid != "" {
				if item.auth != nil {
					replyFunc.TTS.Run2(func(t replyFunc.TTSI) {
						t.Deal(item.uid, map[string]string{
							`{auth}`: fmt.Sprint(item.auth),
							`{msg}`:  item.msg,
						})
					})
				}
				if i, e := strconv.Atoi(item.uid); e == nil {
					if msg := t.K_v.LoadV(`弹幕私信`).(string); msg != "" {
						t.Danmu_Main_mq.Push_tag(`pm`, send.Pm_item{
							Uid: i,
							Msg: msg,
						}) //弹幕私信
					}
				}
				if t.K_v.LoadV(`额外私信对象`).(float64) != 0 {
					if msg, uid := t.K_v.LoadV(`弹幕私信(额外)`).(string), t.K_v.LoadV(`额外私信对象`).(float64); uid != 0 && msg != "" {
						t.Danmu_Main_mq.Push_tag(`pm`, send.Pm_item{
							Uid: int(uid),
							Msg: msg,
						}) //弹幕私信-对额外
					}
				}
			}
		}
		// 反射弹幕机
		if IsOn("反射弹幕机") {
			replyFunc.Danmuji.Run2(func(di replyFunc.DanmujiI) {
				go di.Danmujif(item.msg, Msg_senddanmu)
			})
		}

		var skip bool
		// 附加功能 合并
		replyFunc.DanmuMerge.Run2(func(dmi replyFunc.DanmuMergeI) {
			if i := dmi.Do(item.msg); i > 0 {
				danmulog.I(item.auth, ":", item.msg)
				skip = true
			}
		})
		if skip {
			return
		}
		// 附加功能 更少弹幕
		replyFunc.LessDanmu.Run2(func(i replyFunc.LessDanmuI) {
			if !i.Do(item.msg) {
				danmulog.I(item.auth, ":", item.msg)
				skip = true
			}
		})
		if skip {
			return
		}
		// 表情跳过，避免破坏表情代码
		if !item.hasEmote && IsOn("精简弹幕") {
			replyFunc.ShortDanmu.Run2(func(i interface{ Deal(string) string }) {
				item.msg = i.Deal(item.msg)
			})
		}
	}
	if item.auth != nil {
		danmulog.I(item.auth, ":", item.msg)
	}
	Msg_showdanmu(item)
}

// 弹幕发送
// 传入字符串即可发送
// 需要cookie
func Msg_senddanmu(msg string) {
	if !c.C.IsLogin() || c.C.Roomid == 0 {
		msglog.E(`未登录`)
		return
	}
	_ = send.Danmu_s(msg, c.C.Roomid)
}

// 弹幕显示
// 由于额外功能有些需要显示，为了统一管理，使用此方法进行处理
func Msg_showdanmu(item Danmu_item) {
	//room change
	if item.roomid != 0 && item.roomid != c.C.Roomid {
		return
	}
	//展示
	{
		//直播流服务弹幕
		SendStreamWs(&item)

		if item.auth != nil && !item.hideAuth {
			Gui_show(fmt.Sprint(item.auth)+`: `+item.msg, item.uid)
		} else {
			Gui_show(item.msg, item.uid)
		}
	}
	fmt.Println(item.msg)
}

// type Danmu_mq_t struct {
// 	uid *string
// 	msg *string
// 	// m   map[string]string //tts参数替换列表
// }

// var Danmu_mq = mq.New()

// 消息显示
func Gui_show(m ...string) {
	//m[0]:msg m[1]:uid
	// uid := ""
	// if len(m) > 1 {
	// 	uid = m[1]
	// }
	// Danmu_mq.Push_tag(`danmu`, Danmu_mq_t{
	// 	uid: &uid,
	// 	msg: &m[0],
	// })
}

func Itos(i []interface{}) string {
	r := ""
	for _, v := range i {
		switch v := v.(type) {
		case string:
			r += v
		case int:
			r += strconv.Itoa(v)
		case int64:
			r += strconv.Itoa(int(v))
		case float64:
			r += strconv.Itoa(int(v))
		default:
			fmt.Println("unkonw type", v)
		}
		r += " "
	}
	return r
}

// 弹幕合并
var _ = replyFunc.DanmuMerge.Run(func(dmi replyFunc.DanmuMergeI) error {
	dmi.InitSend(func(roomid int, num uint, msg string) {
		if num > 3 {
			replyFunc.TTS.Run2(func(t replyFunc.TTSI) {
				t.Deal(`0multi`, map[string]string{
					`{num}`: strconv.Itoa(int(num)),
					`{msg}`: msg,
				})
			})
			Msg_showdanmu(Danmu_item{
				msg:    strconv.Itoa(int(num)) + " x " + msg,
				uid:    `0multi`,
				roomid: roomid,
			})
		} else if num > 1 {
			Msg_showdanmu(Danmu_item{
				msg:    strconv.Itoa(int(num)) + " x " + msg,
				uid:    `0default`,
				roomid: roomid,
			})
		}
	})
	return nil
})
