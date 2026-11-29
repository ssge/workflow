package model_test

import (
	"encoding/json"
	"os"
	"slices"
	"strings"
	"testing"

	"github.com/ssge/workflow/internal/model"
)

func TestCorrelationImporter(t *testing.T) {
	const name = "wait.bpmn"
	contents, err := os.ReadFile("../../testdata/correlation/" + name)
	if err != nil {
		t.Fatal(err)
	}
	base := string(contents)
	t.Run("L4_accept_intermediate_message_catch", func(t *testing.T) {
		for _, source := range []string{base, strings.NewReplacer("bpmn:", "flow:", "xmlns:bpmn=", "xmlns:flow=", "zeebe:", "z:", "xmlns:zeebe=", "xmlns:z=").Replace(base)} {
			src := model.NewSource(name, source)
			plan := compile(t, src)
			wire, err := json.Marshal(plan)
			if err != nil {
				t.Fatal(err)
			}
			restored, err := (model.Compiler{}).Restore(wire)
			if err != nil {
				t.Fatal(err)
			}
			for _, p := range []*model.Plan{plan, restored} {
				n, ok := p.Node("catch")
				if !ok || string(n.Kind) != "intermediateCatchEvent" || !slices.Equal(n.Incoming(), []string{"enter"}) ||
					!slices.Equal(n.Outgoing(), []string{"resume"}) || !slices.Equal(p.Sources(), []model.Source{src}) {
					t.Fatalf("message catch or pinned source lost: %+v", n)
				}
			}
		}
	})

	const (
		definition = `<bpmn:messageEventDefinition messageRef="delivery"/>`
		key        = `correlationKey="= &quot;order-&quot; + orderId"`
	)
	// Keep the surrounding graph valid, so the diagnostic identifies the message rule.
	catchStart := strings.Index(base, `<bpmn:intermediateCatchEvent`)
	closeCatch := `</bpmn:intermediateCatchEvent>`
	catchEnd := strings.Index(base, closeCatch) + len(closeCatch)
	withoutCatch := base[:catchStart] + base[catchEnd:]
	linear := strings.Replace(withoutCatch, `sourceRef="begin" targetRef="catch"`, `sourceRef="begin" targetRef="increment"`, 1)
	linear = strings.Replace(linear, `<bpmn:sequenceFlow id="resume" sourceRef="catch" targetRef="increment"/>`, "", 1)
	const boundary = `<bpmn:boundaryEvent id="boundary" attachedToRef="task">` + definition + `</bpmn:boundaryEvent>
		<bpmn:sequenceFlow id="timeout" sourceRef="boundary" targetRef="end"/>`
	const task = `<bpmn:userTask id="task"><bpmn:extensionElements><zeebe:userTask/><zeebe:formDefinition formId="form"/></bpmn:extensionElements></bpmn:userTask>
		<bpmn:sequenceFlow id="after-task" sourceRef="task" targetRef="increment"/>`
	boundaryModel := strings.NewReplacer(`targetRef="increment"`, `targetRef="task"`, `</bpmn:process>`, task+boundary+`</bpmn:process>`).Replace(linear)
	const choice = `<bpmn:exclusiveGateway id="choice" default="enter"/>
		<bpmn:sequenceFlow id="choose" sourceRef="begin" targetRef="choice"/>
		<bpmn:sequenceFlow id="also" sourceRef="choice" targetRef="catch"><bpmn:conditionExpression>= true</bpmn:conditionExpression></bpmn:sequenceFlow>`
	multipleIncoming := strings.NewReplacer(`<bpmn:incoming>enter</bpmn:incoming>`, "", `sourceRef="begin" targetRef="catch"`, `sourceRef="choice" targetRef="catch"`,
		`</bpmn:process>`, choice+`</bpmn:process>`).Replace(base)
	multipleOutgoing := strings.NewReplacer(`<bpmn:outgoing>resume</bpmn:outgoing>`, "", `</bpmn:process>`,
		`<bpmn:sequenceFlow id="also" sourceRef="catch" targetRef="end"/></bpmn:process>`).Replace(base)
	for _, tc := range []struct {
		name, source, element, field string
		code                         model.Code
	}{
		{"message_start", strings.Replace(linear, `<bpmn:startEvent id="begin"/>`, `<bpmn:startEvent id="begin">`+definition+`</bpmn:startEvent>`, 1), "begin", "messageEventDefinition", model.UnsupportedFeature},
		{"message_boundary", boundaryModel, "boundary", "messageEventDefinition", model.UnsupportedFeature},
		{"missing_message_ref", strings.Replace(base, ` messageRef="delivery"`, "", 1), "catch", "messageRef", model.InvalidModel},
		{"dangling_message_ref", strings.Replace(base, `messageRef="delivery"`, `messageRef="not-declared"`, 1), "catch", "messageRef", model.InvalidModel},
		{"missing_name", strings.Replace(base, ` name="Order delivered"`, "", 1), "delivery", "name", model.InvalidModel},
		{"empty_name", strings.Replace(base, `name="Order delivered"`, `name=""`, 1), "delivery", "name", model.InvalidModel},
		{"missing_subscription", strings.Replace(base, `<zeebe:subscription `+key+`/>`, "", 1), "delivery", "subscription", model.InvalidModel},
		{"missing_key", strings.Replace(base, ` `+key, "", 1), "delivery", "correlationKey", model.InvalidModel},
		{"non_FEEL_key", strings.Replace(base, key, `correlationKey="orderId"`, 1), "delivery", "correlationKey", model.InvalidModel},
		{"malformed_FEEL_key", strings.Replace(base, key, `correlationKey="= ("`, 1), "delivery", "correlationKey", model.InvalidModel},
		{"multiple_incoming", multipleIncoming, "catch", "incoming", model.InvalidModel},
		{"multiple_outgoing", multipleOutgoing, "catch", "outgoing", model.InvalidModel},
		{"message_throw", strings.ReplaceAll(base, `intermediateCatchEvent`, `intermediateThrowEvent`), "catch", "intermediateThrowEvent", model.UnsupportedFeature},
		{"message_end", strings.Replace(linear, `<bpmn:endEvent id="end"/>`, `<bpmn:endEvent id="end">`+definition+`</bpmn:endEvent>`, 1), "end", "messageEventDefinition", model.UnsupportedFeature},
	} {
		t.Run("L4_reject_"+tc.name, func(t *testing.T) {
			files := []model.Source{model.NewSource(name, tc.source)}
			if tc.name == "message_boundary" {
				files = append(files, model.NewSource("gate.form", `{"id":"form","type":"default","schemaVersion":19,"components":[]}`))
			}
			d := rejected(t, files...)
			if d.File() != name || d.ElementID() != tc.element || d.Field() != tc.field || d.Code() != tc.code {
				t.Fatalf("diagnostic = %v, want %s %s:%s:%s", d, tc.code, name, tc.element, tc.field)
			}
		})
	}
}
