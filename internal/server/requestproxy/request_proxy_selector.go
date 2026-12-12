package requestproxy

import (
	"crypto/sha256"
	"encoding/binary"
	"math"
	"math/rand/v2"
	"time"
)

// begin starts choosing candidates for one outgoing request.
// With the ip_hash strategy, the same clientKey always gets the same proxy order
func (p *Pool) begin(clientKey string) *proxySelection {
	sel := &proxySelection{pool: p, clientKey: clientKey}
	if p.strategy != StrategyByOrder {
		sel.tried = make([]bool, len(p.members))
	}
	return sel
}

type proxySelection struct {
	pool       *Pool
	clientKey  string
	started    bool
	exhausted  bool
	cursor     int    // by_order only, the index to continue from
	tried      []bool // random and ip_hash only
	hashScores []float64
}

// next returns the candidate to try next, or nil if there's none left.
// Each candidate is returned at most once, blocked proxies are skipped, and the direct candidate always comes last
func (sel *proxySelection) next(now time.Time) *proxyCandidate {
	pool := sel.pool
	first := !sel.started
	sel.started = true
	if sel.exhausted {
		return nil
	}
	if proxy := sel.selectNextProxy(now); proxy != nil {
		return proxy
	}

	sel.exhausted = true
	if pool.direct != nil {
		return pool.direct
	}
	if first {
		// all proxies are blocked, and there's no direct fallback. Still make one attempt instead of failing right away
		indices := make([]int, len(pool.members))
		for i := range indices {
			indices[i] = i
		}
		return pool.members[sel.pick(indices)].server
	}
	return nil
}

func (sel *proxySelection) selectNextProxy(now time.Time) *proxyCandidate {
	pool := sel.pool
	if pool.strategy == StrategyByOrder {
		// never go back, even if a skipped proxy has been unblocked meanwhile
		for sel.cursor < len(pool.members) {
			server := pool.members[sel.cursor].server
			sel.cursor++
			if !server.isBlocked(now) {
				return server
			}
		}
		return nil
	}

	var available []int
	for i, member := range pool.members {
		if !sel.tried[i] && !member.server.isBlocked(now) {
			available = append(available, i)
		}
	}
	if len(available) == 0 {
		return nil
	}
	index := sel.pick(available)
	sel.tried[index] = true
	return pool.members[index].server
}

func (sel *proxySelection) pick(indices []int) int {
	members := sel.pool.members
	switch sel.pool.strategy {
	case StrategyRandom:
		var total int64
		for _, i := range indices {
			total += members[i].weight
		}
		r := rand.Int64N(total)
		for _, i := range indices {
			if r < members[i].weight {
				return i
			}
			r -= members[i].weight
		}
		panic("unreachable")
	case StrategyIpHash:
		if sel.hashScores == nil {
			sel.hashScores = make([]float64, len(members))
			for i, member := range members {
				sel.hashScores[i] = calculateWeightedRendezvousScore(sel.clientKey, member)
			}
		}
		best := indices[0]
		for _, i := range indices[1:] {
			if sel.hashScores[i] > sel.hashScores[best] {
				best = i
			}
		}
		return best
	default:
		return indices[0]
	}
}

// calculateWeightedRendezvousScore uses the logarithmic method of weighted rendezvous hashing.
// A proxy's score depends only on the key, server ID and member weight, so removing a proxy keeps the order of the others.
// See https://datatracker.ietf.org/doc/html/draft-ietf-bess-weighted-hrw-02
func calculateWeightedRendezvousScore(key string, member poolMember) float64 {
	hash := sha256.Sum256([]byte("pavonis:" + key + "|" + member.server.id))
	// uniform in (0, 1), excluding both ends
	u := (float64(binary.BigEndian.Uint64(hash[:8])>>11) + 0.5) / (1 << 53)
	return -float64(member.weight) / math.Log(u)
}
