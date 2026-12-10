// Copyright Semantic STEP Technology GmbH, Germany & DCT Co., Ltd. Tianjin, China

package ssttosvg

import (
	"bytes"
	"encoding/xml"
	"testing"

	"github.com/semanticstep/sst-core/sst"
	"github.com/semanticstep/sst-core/vocabularies/rep"
)

func TestConvertGraphToSVGNodeIdentifiers(t *testing.T) {
	for _, kind := range []string{"uuid", "string", "blank"} {
		t.Run(kind, func(t *testing.T) {
			stage := sst.OpenStage(sst.DefaultTriplexMode)
			defer stage.Close()
			graph := stage.CreateNamedGraph(sst.IRI("urn:test:svg"))
			representation := graph.CreateIRINode("representation", rep.SymbolRepresentation)
			var shape sst.IBNode
			switch kind {
			case "uuid":
				shape = graph.CreateIRINode("00d78ed3-6eee-43f3-85b9-453010a9a32f", rep.Circle)
			case "string":
				shape = graph.CreateIRINode("circle", rep.Circle)
			case "blank":
				shape = graph.CreateBlankNode(rep.Circle)
			}
			shape.AddStatement(rep.Radius, sst.Double(5))
			representation.AddStatement(rep.Item, shape)
			style := graph.CreateIRINode("style")
			style.AddStatement(rep.FillColour, sst.String("color:red"))
			style.AddStatement(rep.CurveColour, sst.String("color:blue"))
			style.AddStatement(rep.CurveWidth, sst.Double(2))
			styled := graph.CreateIRINode("styled", rep.StyledItem)
			styled.AddStatement(rep.ItemToStyle, shape)
			styled.AddStatement(rep.Style, style)
			var output bytes.Buffer
			if err := ConvertGraphToSVG(graph, &output); err != nil {
				t.Fatal(err)
			}
			var svg struct {
				Circle []circle `xml:"circle"`
			}
			if err := xml.Unmarshal(output.Bytes(), &svg); err != nil {
				t.Fatal(err)
			}
			if len(svg.Circle) != 1 {
				t.Fatalf("expected one circle, got %d", len(svg.Circle))
			}
			c := svg.Circle[0]
			if c.R != "5.000000" || c.Fill != "red" || c.Stroke != "blue" || c.StrokeWidth != "2.000000" {
				t.Fatalf("unexpected circle geometry or style: %+v", c)
			}
		})
	}
}

func TestStyleMapDistinguishesNamedGraphs(t *testing.T) {
	stage := sst.OpenStage(sst.DefaultTriplexMode)
	defer stage.Close()
	graph := stage.CreateNamedGraph(sst.IRI("urn:test:first"))
	other := stage.CreateNamedGraph(sst.IRI("urn:test:second"))
	first := graph.CreateIRINode("circle", rep.Circle)
	second := other.CreateIRINode("circle", rep.Circle)
	for i, shape := range []sst.IBNode{first, second} {
		colour := []string{"red", "blue"}[i]
		style := graph.CreateIRINode("style-" + colour)
		style.AddStatement(rep.FillColour, sst.String(colour))
		styled := graph.CreateIRINode("styled-"+colour, rep.StyledItem)
		styled.AddStatement(rep.ItemToStyle, shape)
		styled.AddStatement(rep.Style, style)
	}
	styles := generateStyleMap(graph)
	if len(styles) != 2 {
		t.Fatalf("expected two distinct style entries, got %d", len(styles))
	}
	if getCircleMap(first, styles)["fillColour"] != "red" || getCircleMap(second, styles)["fillColour"] != "blue" {
		t.Fatal("styles were mixed between NamedGraphs")
	}
}
