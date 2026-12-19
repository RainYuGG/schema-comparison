package schema

import (
	"crypto/sha256"
	"encoding/json"
	"maps"
	"slices"
)

type Definition struct {
	Hash, Body []byte
}

func Define(a Attributes) Definition {
	body, _ := json.Marshal(a) // encoding/json sorts string map keys
	hash := sha256.Sum256(body)
	return Definition{hash[:], body}
}

type Difference struct {
	Status           string
	Missing, Changed []string
	Variants         []Definition
	Members          map[string]int
}

func Compare(peers []string, values map[string]Definition) Difference {
	d := Difference{Status: "MATCHED", Members: map[string]int{}}
	numbers := map[string]int{}
	for _, peer := range peers {
		v, ok := values[peer]
		if !ok {
			d.Missing = append(d.Missing, peer)
			d.Members[peer] = 0
			continue
		}
		n := numbers[string(v.Hash)]
		if n == 0 {
			d.Variants = append(d.Variants, v)
			n = len(d.Variants)
			numbers[string(v.Hash)] = n
		}
		d.Members[peer] = n
	}
	if len(d.Variants) > 1 {
		d.Status = "DIFFERENT"
		changed := map[string]bool{}
		var first Attributes
		json.Unmarshal(d.Variants[0].Body, &first)
		for _, v := range d.Variants[1:] {
			var a Attributes
			json.Unmarshal(v.Body, &a)
			for k, value := range a {
				if x, ok := first[k]; !ok || x != value {
					changed[k] = true
				}
			}
			for k := range first {
				if _, ok := a[k]; !ok {
					changed[k] = true
				}
			}
		}
		d.Changed = slices.Sorted(maps.Keys(changed))
	}
	// A partial object can still have multiple definitions among present peers.
	if len(d.Missing) > 0 {
		d.Status = "MISSING"
	}
	return d
}
