// 离线教学示例。入口意图和模型决策使用固定样例，工具只查询内存里的模拟数据。
package main

import (
	"errors"
	"flag"
	"fmt"
	"os"
	"strings"
	"time"
)

type trip struct {
	from, to, date string
	maxYuan        int
	allowFlight    bool
}

const request = "查上海到北京的差旅方案，优先高铁，没票可飞。总价含机场接驳不超600元，只查不订。"

// 只识别教学用的这一句话，相当于回放 Router 的一次结构化输出。
func recognize(input string) (trip, error) {
	if input != request {
		return trip{}, errors.New("示例路由仅支持内置的差旅请求")
	}
	return trip{from: "上海", to: "北京", maxYuan: 600, allowFlight: true}, nil
}

type step string

const (
	policy   step = "读差旅政策"
	rail     step = "查高铁余票"
	flight   step = "查机票"
	transfer step = "查机场接驳价"
	verify   step = "核验总价并答复"
)

type quote struct {
	id   string
	yuan int
}

type observation string

const (
	start      observation = "开始查询"
	needCodes  observation = "需要站码"
	codesReady observation = "已取得站码"
	timeout    observation = "查询超时"
	soldOut    observation = "已确认售罄"
	available  observation = "有可售报价"
)

type railQuery struct {
	origin, destination, date string
}

// 模拟只读 RPC。同一个请求在不同场景得到不同 Observation。
func searchRail(q railQuery, scenario string, retried bool) (observation, quote) {
	switch {
	case q.origin == "上海" && q.destination == "北京":
		return needCodes, quote{}
	case scenario == "retry" && !retried:
		return timeout, quote{}
	case scenario == "replan" || scenario == "overbudget":
		return soldOut, quote{}
	default:
		return available, quote{"G-demo", 500}
	}
}

// 单步 ReAct 的教学替身。真实模型在这里看「当前步骤 + 工具 + 历次观测」选下一动作。
func findRail(t trip, scenario string) (observation, quote, error) {
	q := railQuery{t.from, t.to, t.date}
	obs := start
	retried := false
	var offer quote
	for turn := 0; turn < 5; turn++ {
		switch obs {
		case needCodes:
			q.origin, q.destination = "SH-demo", "BJ-demo"
			obs = codesReady
			fmt.Printf("    resolve_stations(%s, %s) → %s, %s\n", t.from, t.to, q.origin, q.destination)
		case start, codesReady, timeout:
			if obs == timeout {
				if retried {
					return obs, quote{}, errors.New("只读查询重试次数耗尽")
				}
				retried = true
				fmt.Println("    retry：原参数再查一次")
			}
			obs, offer = searchRail(q, scenario, retried)
			fmt.Printf("    search_rail(%s, %s, %s) → %s\n", q.origin, q.destination, q.date, obs)
			if obs == available || obs == soldOut {
				return obs, offer, nil
			}
		}
	}
	return obs, quote{}, errors.New("当前步骤超出工具调用预算")
}

func printPlan(version int, pending []step) {
	names := make([]string, 0, len(pending))
	for _, s := range pending {
		names = append(names, string(s))
	}
	fmt.Printf("Plan v%d 待执行：%s\n", version, strings.Join(names, " → "))
}

func run(scenario string) error {
	fmt.Println("用户：", request)
	t, err := recognize(request)
	if err != nil {
		return err
	}
	fmt.Printf("Ingress：intent=trip_search，%s→%s，上限=%d 元，缺 date\n", t.from, t.to, t.maxYuan)
	if t.date == "" {
		fmt.Println("助手：哪天出发？\n用户：2026-12-18")
		// 回放第二轮用户输入，在原意图下补槽。
		date, err := time.Parse("2006-01-02", "2026-12-18")
		if err != nil {
			return err
		}
		t.date = date.Format("2006-01-02")
	}

	version := 1
	pending := []step{policy, rail, verify}
	printPlan(version, pending)
	var policyLimit int
	var fare, shuttle quote
	var arrivalAirport string
	for len(pending) > 0 {
		s := pending[0]
		pending = pending[1:]
		fmt.Printf("  [v%d] %s\n", version, s)
		switch s {
		case policy:
			policyLimit = 650
			fmt.Printf("    差旅政策 P-demo：含接驳上限 %d 元\n", policyLimit)
		case rail:
			obs, offer, err := findRail(t, scenario)
			if err != nil {
				return err
			}
			if obs == soldOut && t.allowFlight && version == 1 {
				fmt.Println("    checkpoint：高铁无票，沿用已查政策与用户授权，改写剩余步骤")
				pending = []step{flight, transfer, verify}
				version++
				printPlan(version, pending)
				continue
			}
			if obs != available {
				return errors.New("没有可用高铁报价，当前约束下无法继续")
			}
			fare = offer
		case flight:
			fare, arrivalAirport = quote{"F-demo", 530}, "PEK"
			fmt.Printf("    %s：机票 %d 元，到达机场 %s\n", fare.id, fare.yuan, arrivalAirport)
		case transfer:
			if arrivalAirport == "" {
				return errors.New("缺少航班到达机场，无法核算接驳价")
			}
			shuttle = quote{arrivalAirport + "接驳", 40}
			if scenario == "overbudget" {
				shuttle.yuan = 90
			}
			fmt.Printf("    %s：%d 元\n", shuttle.id, shuttle.yuan)
		case verify:
			total := fare.yuan + shuttle.yuan
			fmt.Printf("    %s %d + 接驳 %d = %d 元；用户上限 %d，公司上限 %d\n",
				fare.id, fare.yuan, shuttle.yuan, total, t.maxYuan, policyLimit)
			if total > t.maxYuan || total > policyLimit {
				fmt.Println("答复：本次查询没有符合预算的方案。")
				return nil
			}
			fmt.Printf("答复：%s %s→%s 可选 %s，总价 %d 元。\n", t.date, t.from, t.to, fare.id, total)
		}
	}
	return nil
}

func main() {
	scenario := flag.String("case", "replan", "happy | retry | replan | overbudget")
	flag.Parse()
	switch *scenario {
	case "happy", "retry", "replan", "overbudget":
		if err := run(*scenario); err != nil {
			fmt.Fprintln(os.Stderr, err)
			os.Exit(1)
		}
	default:
		fmt.Fprintln(os.Stderr, "可选场景：happy、retry、replan、overbudget")
		os.Exit(2)
	}
}
