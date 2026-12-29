package snmp

import (
	"context"
	"strconv"
	"strings"

	"github.com/gosnmp/gosnmp"
)

// SNMPv1 отличается от v2c в трёх местах. Если в запросе есть хоть один
// отсутствующий OID, устройство отвергает запрос целиком (noSuchName). Нет
// GETBULK, и таблицы читаются только по строке. Нет 64-битных счётчиков.

// v1Columns — какие колонки больших таблиц действительно нужны. Все они
// запрашиваются одним GETNEXT: по строке за запрос, а не по ячейке, иначе
// коммутатор на 48 портов не успеть опросить за отведённое время.
var v1Columns = map[string][]int{
	oidIfTable:   {1, 2, 3, 5, 6, 7, 8, 10, 16},
	oidIfXTable:  {1, 15, 17, 18, 19}, // 6 и 10 — 64-битные счётчики, в v1 их нет
	oidHrStorage: {2, 3, 4, 5, 6},
	oidFdb:       {2, 3},
	oidQFdb:      {2, 3},
}

// getV1 читает значения, убирая из запроса те OID, которых на устройстве нет.
func getV1(g *gosnmp.GoSNMP, oids []string) ([]gosnmp.SnmpPDU, error) {
	oids = append([]string(nil), oids...)
	for len(oids) > 0 {
		r, err := g.Get(oids)
		if err != nil {
			return nil, friendly(err)
		}
		if r.Error == gosnmp.NoError {
			return r.Variables, nil
		}
		if i := int(r.ErrorIndex); r.Error != gosnmp.TooBig && i >= 1 && i <= len(oids) {
			oids = append(oids[:i-1], oids[i:]...)
			continue
		}
		if len(oids) == 1 {
			return nil, nil
		}
		// ответ не помещается в пакет или устройство не сказало, какой OID лишний
		half := len(oids) / 2
		a, err := getV1(g, oids[:half])
		if err != nil {
			return nil, err
		}
		b, err := getV1(g, oids[half:])
		return append(a, b...), err
	}
	return nil, nil
}

// walkV1 обходит ветку запросами GETNEXT.
func walkV1(g *gosnmp.GoSNMP, root string, fn gosnmp.WalkFunc) error {
	cols := []column{{root, root}}
	if list := v1Columns[root]; list != nil {
		cols = cols[:0]
		for _, c := range list {
			col := root + "." + strconv.Itoa(c)
			cols = append(cols, column{col, col})
		}
	}
	return walkColumns(g, cols, fn)
}

type column struct{ root, at string } // колонка и последний прочитанный OID

func walkColumns(g *gosnmp.GoSNMP, cols []column, fn gosnmp.WalkFunc) error {
	for len(cols) > 0 {
		oids := make([]string, len(cols))
		for i, c := range cols {
			oids[i] = c.at
		}
		r, err := g.GetNext(oids)
		if err != nil {
			return err
		}
		if r.Error != gosnmp.NoError {
			if i := int(r.ErrorIndex); r.Error != gosnmp.TooBig && i >= 1 && i <= len(cols) {
				cols = append(cols[:i-1], cols[i:]...) // за этой колонкой данных больше нет
				continue
			}
			if len(cols) == 1 {
				return nil
			}
			// строка не помещается в пакет: дочитываем каждую колонку отдельно
			for _, c := range cols {
				if err := walkColumns(g, []column{c}, fn); err != nil {
					return err
				}
			}
			return nil
		}
		next := cols[:0]
		for i, c := range cols {
			if i >= len(r.Variables) {
				break
			}
			v := r.Variables[i]
			// вышли за колонку или устройство пошло по кругу
			if !strings.HasPrefix(v.Name, c.root+".") || !oidAfter(v.Name, c.at) {
				continue
			}
			if err := fn(v); err != nil {
				return err
			}
			next = append(next, column{c.root, v.Name})
		}
		cols = next
	}
	return nil
}

// oidAfter — идёт ли a в дереве MIB строго после b.
func oidAfter(a, b string) bool {
	x, y := strings.Split(a, "."), strings.Split(b, ".")
	for i := 0; i < len(x) && i < len(y); i++ {
		if x[i] == y[i] {
			continue
		}
		m, _ := strconv.ParseUint(x[i], 10, 32)
		n, _ := strconv.ParseUint(y[i], 10, 32)
		return m > n
	}
	return len(x) > len(y)
}

// Detect узнаёт, на какой версии устройство отвечает с этим community: старые
// знают только v1. Обе версии спрашиваем одновременно, чтобы не ждать дважды
// там, где SNMP нет вовсе. Если отвечают обе, выбирается v2c.
func Detect(ctx context.Context, addr string, a Auth) (Auth, error) {
	if a.Version != "2c" {
		_, err := Identify(ctx, addr, a)
		return a, err
	}
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	old := a
	old.Version = "1"
	oldErr := make(chan error, 1)
	go func() {
		_, err := Identify(ctx, addr, old)
		oldErr <- err
	}()
	_, err := Identify(ctx, addr, a)
	if err == nil {
		return a, nil
	}
	if <-oldErr == nil {
		return old, nil
	}
	return a, err
}
