package weightadvice

import (
	"math"
	"strings"

	"fitlog/internal/training/progression"
)

const kgPerPound = 0.45359237

// The one-decimal labels recorded in FitLog use e.g. 160 lb = 72.5 kg,
// 170 lb = 77 kg and 180 lb = 81.5 kg. Keep new targets on that same scale.
func journalStackKG(pounds int) float64 {
	return math.Round(float64(pounds)*0.453*10) / 10
}

// StackPounds returns the pin label for a stack whose plates are marked in pounds.
func (e Exercise) StackPounds(kg float64) int {
	if e.StackStepLB == 0 {
		return 0
	}
	return int(math.Round(kg / kgPerPound))
}

func (e *Exercise) prescribe(equipment string, action progression.Action) {
	if e.WorkingSets > 0 && len(e.CurrentWorkingSets) >= e.WorkingSets {
		e.Completed = true
	}
	if e.Completed {
		return
	}
	if !e.Overridden {
		e.chooseLoads(equipment, action)
	}
	e.TargetReps = e.exactReps()
}

func (e *Exercise) chooseLoads(equipment string, action progression.Action) {
	base := e.WeightKG
	increase := action == progression.ActionIncrease
	observed := len(e.PreviousWorkingSets) > 0
	switch {
	case len(e.CurrentWorkingSets) > 0:
		base = e.CurrentWorkingSets[len(e.CurrentWorkingSets)-1].WeightKG
		e.Bodyweight = base == nil
		e.Reason = "За основу взят последний рабочий подход сегодня."
		increase = false
		observed = true
	case increase && base != nil:
		// A running session can contain a snapshot calculated with the old program step.
		previous := math.Round((*base-e.StepKG)*1000) / 1000
		base = &previous
	}
	e.WeightKG = base
	kind := equipmentKind(equipment)
	namedKind := equipmentKind(e.Name)
	if kind == "" || namedKind == "assisted" {
		kind = namedKind
	}
	if base == nil {
		if kind == "bodyweight" {
			e.Bodyweight = true
			e.Reason = "Упражнение выполняется с собственным весом."
		}
		return
	}
	step := e.StepKG
	switch kind {
	case "dumbbell":
		step = 2
	case "barbell":
		step = 5
	case "stack":
		step, e.StackStepLB = e.stackIncrement(*base)
	case "assisted", "ambiguous":
		step = 0
	}
	e.StepKG = step
	if step == 0 {
		if kind == "stack" && !observed {
			e.WeightKG = nil
			e.Reason = "Шкала тренажёра неизвестна. Запиши вес первого рабочего подхода."
		} else if increase {
			e.Reason = "Шаг нагрузки неизвестен. Сохранён последний рабочий вес."
		}
		return
	}

	kg := *base
	if kind == "dumbbell" || (kind == "barbell" && !observed) {
		kg = max(step, math.Floor(kg/step)*step)
	}
	if increase {
		kg = e.adjacentWeight(kg, 1)
		e.Reason = "Все рабочие подходы достигли верхней границы повторений. Вес увеличен на одно деление."
	} else if kg != *base {
		e.Reason = "Вес округлён до доступного деления снаряда."
	}
	e.WeightKG = &kg
	lighter := e.adjacentWeight(kg, -1)
	if lighter <= 0 {
		return
	}
	if len(e.CurrentWorkingSets) == 0 && e.belowRepFloorAt(kg) {
		e.WeightKG = &lighter
		e.Reason = "Во всех рабочих подходах повторов было меньше цели. Вес снижен на одно деление."
		return
	}
	e.LighterKG = &lighter
}

func (e Exercise) belowRepFloorAt(kg float64) bool {
	if e.WorkingSets == 0 || len(e.PreviousWorkingSets) != e.WorkingSets {
		return false
	}
	for _, set := range e.PreviousWorkingSets {
		if !sameLoad(set.WeightKG, &kg) || set.Reps >= e.MinReps {
			return false
		}
	}
	return true
}

func equipmentKind(label string) string {
	name := strings.ToLower(label)
	switch {
	case strings.Contains(name, "собственный вес"), strings.Contains(name, "bodyweight"), name == "скручивания на наклонной платформе":
		return "bodyweight"
	case strings.Contains(name, "гравитрон"), strings.Contains(name, "assisted"), strings.Contains(name, "противовес"):
		return "assisted"
	case strings.Contains(name, "гантел") && strings.Contains(name, "штанг"):
		return "ambiguous"
	case strings.Contains(name, "гантел"), strings.Contains(name, "dumbbell"), strings.Contains(name, "бицепс с супинацией"):
		return "dumbbell"
	case strings.Contains(name, "штанг"), strings.Contains(name, "barbell"), strings.Contains(name, "смите"), strings.Contains(name, "smith"):
		return "barbell"
	case strings.Contains(name, "блок"), strings.Contains(name, "кроссовер"), strings.Contains(name, "тренаж"), strings.Contains(name, "machine"), strings.Contains(name, "cable"):
		return "stack"
	default:
		return ""
	}
}

// Metric stacks and pound stacks both occur in the journal, even for the same
// movement. Use the actual load to identify the scale before adding a plate.
func (e Exercise) stackIncrement(kg float64) (stepKG float64, stepLB int) {
	// Some programs specify the actual stack increment in kg. A 1 kg
	// placeholder from older imports conveys no information about the plates.
	lb := stackPlate(kg)
	for _, pounds := range []int{5, 10} {
		if math.Abs(e.StepKG-float64(pounds)*kgPerPound) < 0.05 && lb > 0 && lb%pounds == 0 {
			return e.StepKG, pounds
		}
	}
	if kg > 0 && math.Mod(kg, 5) == 0 {
		return 5, 0
	}

	if lb == 0 {
		if e.StepKG > 1 && kg > 0 && math.Abs(kg/e.StepKG-math.Round(kg/e.StepKG)) < 0.001 {
			return e.StepKG, 0
		}
		return 0, 0
	}
	stepLB = 10
	for _, sets := range [][]Set{e.PreviousWorkingSets, e.CurrentWorkingSets} {
		for _, set := range sets {
			if set.WeightKG != nil && math.Mod(*set.WeightKG, 5) != 0 && stackPlate(*set.WeightKG)%10 == 5 {
				stepLB = 5
			}
		}
	}
	if lb%10 == 5 {
		stepLB = 5
	}
	return float64(stepLB) * kgPerPound, stepLB
}

func stackPlate(kg float64) int {
	lb := int(math.Round(kg / kgPerPound))
	if lb <= 0 || lb%5 != 0 {
		return 0
	}
	if math.Abs(float64(lb)*kgPerPound-kg) <= 0.1 || math.Abs(journalStackKG(lb)-kg) <= 0.001 {
		return lb
	}
	return 0
}

func (e Exercise) adjacentWeight(kg float64, direction int) float64 {
	if e.StackStepLB != 0 {
		pounds := e.StackPounds(kg) + direction*e.StackStepLB
		return journalStackKG(pounds)
	}
	return math.Round((kg+float64(direction)*e.StepKG)*1000) / 1000
}

func (e Exercise) exactReps() int {
	target := e.MinReps
	if len(e.CurrentWorkingSets) > 0 {
		target = e.CurrentWorkingSets[len(e.CurrentWorkingSets)-1].Reps
	} else {
		// Pick a repeatable target for every set at the selected weight. After
		// increasing the load, there is no matching set and the range restarts.
		matched := 0
		canProgress := true
		for _, set := range e.PreviousWorkingSets {
			if !sameLoad(set.WeightKG, e.WeightKG) {
				continue
			}
			if matched == 0 || set.Reps < target {
				target = set.Reps
			}
			matched++
			if set.RIR != nil && e.TargetRIR != nil && *set.RIR < *e.TargetRIR {
				canProgress = false
			}
		}
		if matched > 0 && matched == e.WorkingSets && canProgress && !e.Overridden {
			target++
		}
	}
	return min(e.MaxReps, max(e.MinReps, target))
}

func sameLoad(a, b *float64) bool {
	if a == nil || b == nil {
		return a == b
	}
	return math.Abs(*a-*b) < 0.001
}
