// Copyright Semantic STEP Technology GmbH, Germany & DCT Co., Ltd. Tianjin, China

package p21

import (
	"bufio"
	"bytes"
	"errors"
	"fmt"
	"io"
	"log"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"

	"github.com/semanticstep/sst-core/sst"
	"github.com/semanticstep/sst-core/tools/filterextraction"
	"github.com/semanticstep/sst-core/tools/validate"
	"github.com/semanticstep/sst-core/vocabularies/lci"
	"github.com/semanticstep/sst-core/vocabularies/owl"
	"github.com/semanticstep/sst-core/vocabularies/qau"
	"github.com/semanticstep/sst-core/vocabularies/rdf"
	"github.com/semanticstep/sst-core/vocabularies/rdfs"
	"github.com/semanticstep/sst-core/vocabularies/rep"
	"github.com/semanticstep/sst-core/vocabularies/ssmeta"
	"github.com/semanticstep/sst-core/vocabularies/sso"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

type errorReporterFunc func(v ...interface{})

func (f errorReporterFunc) Println(v ...interface{}) { f(v...) }

func TestParseReportsSurvivingUnmappedEntities(t *testing.T) {
	for _, tc := range []struct {
		name    string
		records string
		link    sst.Node
	}{
		{
			name: "ANGULAR_SIZE",
			records: `#10=ANGULAR_SIZE(#9,'angle',.EQUAL.);
#11=REPRESENTATION('',(#12),#13);
#12=DESCRIPTIVE_REPRESENTATION_ITEM('description','value');
#13=REPRESENTATION_CONTEXT('','');
#14=DIMENSIONAL_CHARACTERISTIC_REPRESENTATION(#10,#11);`,
			link: sso.DimensionalCharacteristicValue,
		},
		{
			name: "PLACED_DATUM_TARGET_FEATURE",
			records: `#10=PLACED_DATUM_TARGET_FEATURE('target','point',#8,.T.,'4');
#14=SHAPE_ASPECT_RELATIONSHIP('','',#10,#9);`,
			link: sso.ShapeElementRelationship,
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			source := strings.Replace(shapeAspectOfProductDefinitionShapeP21, "#9=SHAPE_ASPECT", tc.records+"\n#15=ID_ATTRIBUTE('unmapped-target',#10);\n#9=SHAPE_ASPECT", 1)
			for _, report := range []bool{true, false} {
				var messages []string
				var reporter ErrorReporter
				if report {
					reporter = errorReporterFunc(func(v ...interface{}) { messages = append(messages, fmt.Sprint(v...)) })
				}
				graph, err := Import(bufio.NewReader(strings.NewReader(source)), reporter)
				require.NoError(t, err)
				t.Cleanup(graph.Stage().Close)
				var target sst.IBNode
				require.NoError(t, graph.ForIRINodes(func(node sst.IBNode) error {
					for _, id := range node.GetObjects(sso.ID) {
						if id == sst.String("unmapped-target") {
							target = node
						}
					}
					return nil
				}))
				require.NotNil(t, target)
				assert.Empty(t, target.GetObjects(rdf.Type), "do not invent an ontology mapping")
				assert.Len(t, target.GetObjects(tc.link), 1, "preserve the semantic relationship")
				if report {
					require.Len(t, messages, 1, "report the node once, not once per surviving Triple")
					assert.Contains(t, messages[0], tc.name)
					assert.Contains(t, messages[0], graph.IRI().String())
					assert.Contains(t, messages[0], ":"+target.Fragment())
					assert.Contains(t, messages[0], "Affected nodes: 1")
					assert.Contains(t, messages[0], "no STEP entity mapping")
				} else {
					assert.Empty(t, messages)
				}
			}
		})
	}
}

func TestParseDoesNotReportConsumedUnmappedEntities(t *testing.T) {
	source := strings.Replace(shapeAspectOfProductDefinitionShapeP21, "#9=SHAPE_ASPECT", "#10=ANGULAR_SIZE(#9,'unreferenced',.EQUAL.);\n#9=SHAPE_ASPECT", 1)
	var messages []string
	graph, err := Import(bufio.NewReader(strings.NewReader(source)), errorReporterFunc(func(v ...interface{}) {
		messages = append(messages, fmt.Sprint(v...))
	}))
	require.NoError(t, err)
	t.Cleanup(graph.Stage().Close)
	assert.Empty(t, messages, "semantic lifting and cleanup must run before reporting")
	require.Len(t, nodesOfType(t, graph, sso.Part_PartDesign), 1)
}

func TestParseGroupsUnmappedEntityDiagnostics(t *testing.T) {
	records := `#10=ANGULAR_SIZE(#9,'angle',.EQUAL.);
#11=ANGULAR_SIZE(#9,'other angle',.EQUAL.);
#12=PLACED_DATUM_TARGET_FEATURE('target','point',#8,.T.,'4');
#13=ID_ATTRIBUTE('angle-a',#10);
#14=ID_ATTRIBUTE('angle-b',#11);
#15=ID_ATTRIBUTE('target',#12);
`
	source := strings.Replace(shapeAspectOfProductDefinitionShapeP21, "#9=SHAPE_ASPECT", records+"#9=SHAPE_ASPECT", 1)
	var messages []string
	graph, err := Import(bufio.NewReader(strings.NewReader(source)), errorReporterFunc(func(v ...interface{}) {
		messages = append(messages, fmt.Sprint(v...))
	}))
	require.NoError(t, err)
	t.Cleanup(graph.Stage().Close)
	require.Len(t, messages, 2)
	assert.Contains(t, messages[0], "STEP entity: ANGULAR_SIZE\n  Affected nodes: 2")
	assert.Contains(t, messages[1], "STEP entity: PLACED_DATUM_TARGET_FEATURE\n  Affected nodes: 1")
	for _, message := range messages {
		assert.Contains(t, message, "WARNING: missing ontology mapping")
		assert.Contains(t, message, "Action: add the ontology entity/attribute mappings")
		assert.Contains(t, message, "Conversion continued")
	}
	var fragments []string
	require.NoError(t, graph.ForIRINodes(func(node sst.IBNode) error {
		for _, id := range node.GetObjects(sso.ID) {
			index := -1
			switch id {
			case sst.String("angle-a"), sst.String("angle-b"):
				index = 0
				fragments = append(fragments, node.Fragment())
			case sst.String("target"):
				index = 1
			}
			if index >= 0 {
				assert.Equal(t, 1, strings.Count(messages[index], ":"+node.Fragment()))
			}
		}
		return nil
	}))
	require.Len(t, fragments, 2)
	if fragments[0] > fragments[1] {
		fragments[0], fragments[1] = fragments[1], fragments[0]
	}
	assert.Less(t, strings.Index(messages[0], fragments[0]), strings.Index(messages[0], fragments[1]))
}

const minimalP21 = `ISO-10303-21;
HEADER;
FILE_DESCRIPTION(('minimal'), '2;1');
FILE_NAME('demo', '2003-12-27T11:57:53', ('SST'), ('SST'), ' ', 'SST', ' ');
FILE_SCHEMA (('AUTOMOTIVE_DESIGN { 1 0 10303 214 2 1 1}'));
ENDSEC;
DATA;
ENDSEC;
END-ISO-10303-21;
`

func TestParseResolvesPredefinedCurveFonts(t *testing.T) {
	for _, tc := range []struct {
		name string
		font sst.Elementer
	}{
		{"continuous", rep.DraughtingPreDefinedCurveFont_continuous},
		{"CONTINUOUS", rep.DraughtingPreDefinedCurveFont_continuous},
		{"chain", rep.DraughtingPreDefinedCurveFont_chain},
		{"chain double dash", rep.DraughtingPreDefinedCurveFont_chain_double_dash},
		{"dashed", rep.DraughtingPreDefinedCurveFont_dashed},
		{"dotted", rep.DraughtingPreDefinedCurveFont_dotted},
	} {
		t.Run(tc.name, func(t *testing.T) {
			records := fmt.Sprintf(`
#1=COLOUR_RGB('',1.,0.,0.);
#2=DRAUGHTING_PRE_DEFINED_CURVE_FONT('%s');
#3=CURVE_STYLE('first',#2,0.18,#1);
#4=CURVE_STYLE('second',#2,0.18,#1);
`, tc.name)
			graph, err := Import(bufio.NewReader(strings.NewReader(strings.Replace(minimalP21, "DATA;", "DATA;"+records, 1))), nil)
			require.NoError(t, err)
			t.Cleanup(graph.Stage().Close)
			assert.Empty(t, nodesOfType(t, graph, rep.DraughtingPreDefinedCurveFont))
			styles := nodesOfType(t, graph, rep.CurveStyle)
			require.Len(t, styles, 2)
			colours := nodesOfType(t, graph, rep.ColourRGB)
			require.Len(t, colours, 1)
			for _, style := range styles {
				fonts := style.GetObjects(rep.CurveFont)
				require.Len(t, fonts, 1)
				font, ok := fonts[0].(sst.IBNode)
				require.True(t, ok)
				assert.True(t, font.Is(tc.font))
				assert.NotEqual(t, graph.IRI(), font.OwningGraph().IRI(), "reference the vocabulary, not a new local font")
				assert.Equal(t, []sst.Term{sst.Double(0.18)}, style.GetObjects(rep.CurveWidth))
				assert.Equal(t, []sst.Term{colours[0]}, style.GetObjects(rep.CurveColour))
			}
		})
	}
}

func TestParseRejectsUnknownPredefinedCurveFont(t *testing.T) {
	for _, name := range []string{"unknown font", "BMP", ".continuous.", " continuous "} {
		t.Run(name, func(t *testing.T) {
			record := fmt.Sprintf("DATA;\n#1=DRAUGHTING_PRE_DEFINED_CURVE_FONT('%s');", name)
			graph, err := Import(bufio.NewReader(strings.NewReader(strings.Replace(minimalP21, "DATA;", record, 1))), nil)
			if graph != nil {
				t.Cleanup(graph.Stage().Close)
			}
			require.ErrorContains(t, err, "DRAUGHTING_PRE_DEFINED_CURVE_FONT")
			require.ErrorContains(t, err, name)
		})
	}
}

func TestParseKeepsNonEnumerationFont(t *testing.T) {
	source := strings.Replace(minimalP21, "DATA;", "DATA;\n#1=PRE_DEFINED_CURVE_FONT('continuous');", 1)
	graph, err := Import(bufio.NewReader(strings.NewReader(source)), nil)
	require.NoError(t, err)
	t.Cleanup(graph.Stage().Close)
	fonts := nodesOfType(t, graph, rep.PreDefinedCurveFont)
	require.Len(t, fonts, 1)
	assert.Equal(t, []sst.Term{sst.String("continuous")}, fonts[0].GetObjects(rdfs.Label))
}

func TestParseDoesNotDiscardPredefinedFontMetadata(t *testing.T) {
	source := strings.Replace(minimalP21, "DATA;", "DATA;\n#1=DRAUGHTING_PRE_DEFINED_CURVE_FONT('continuous');\n#2=ID_ATTRIBUTE('custom-font-id',#1);", 1)
	graph, err := Import(bufio.NewReader(strings.NewReader(source)), nil)
	if graph != nil {
		t.Cleanup(graph.Stage().Close)
	}
	require.ErrorContains(t, err, "metadata")
}

func TestParseMapsSelectSetMembers(t *testing.T) {
	for _, tc := range []struct {
		name, members string
		u, v          []sst.Term
	}{
		{"both", "U_DIRECTION_COUNT(2),V_DIRECTION_COUNT(3)", []sst.Term{sst.IntegerOf(2)}, []sst.Term{sst.IntegerOf(3)}},
		{"reversed", "V_DIRECTION_COUNT(3),U_DIRECTION_COUNT(2)", []sst.Term{sst.IntegerOf(2)}, []sst.Term{sst.IntegerOf(3)}},
		{"u only", "U_DIRECTION_COUNT(2)", []sst.Term{sst.IntegerOf(2)}, nil},
		{"v only", "V_DIRECTION_COUNT(3)", nil, []sst.Term{sst.IntegerOf(3)}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			records := fmt.Sprintf("\n#1=COLOUR_RGB('',1.,0.,0.);\n#2=CURVE_STYLE('style',$,1.,#1);\n#3=SURFACE_STYLE_PARAMETER_LINE(#2,(%s));\n", tc.members)
			graph, err := Import(bufio.NewReader(strings.NewReader(strings.Replace(minimalP21, "DATA;", "DATA;"+records, 1))), nil)
			require.NoError(t, err)
			t.Cleanup(graph.Stage().Close)
			lines := nodesOfType(t, graph, rep.SurfaceStyleParameterLine)
			require.Len(t, lines, 1)
			assert.ElementsMatch(t, tc.u, lines[0].GetObjects(rep.SurfaceStyleParameterLine_u_count))
			assert.ElementsMatch(t, tc.v, lines[0].GetObjects(rep.SurfaceStyleParameterLine_v_count))
			styles := nodesOfType(t, graph, rep.CurveStyle)
			require.Len(t, styles, 1)
			assert.Equal(t, []sst.Term{styles[0]}, lines[0].GetObjects(rep.SurfaceStyleParameterLine_style))
			assert.Empty(t, nodesOfType(t, graph, ssmeta.DefinedType))
		})
	}

	t.Run("text box uses the same ontology mapping", func(t *testing.T) {
		records := `
#1=COLOUR_RGB('',1.,0.,0.);
#2=TEXT_STYLE_FOR_DEFINED_FONT(#1);
#3=TEXT_STYLE_WITH_BOX_CHARACTERISTICS('box',#2,(BOX_WIDTH(3.5),BOX_HEIGHT(POSITIVE_RATIO_MEASURE(2.5)),BOX_SLANT_ANGLE(PLANE_ANGLE_MEASURE(0.1)),BOX_ROTATE_ANGLE(0.2)));
`
		graph, err := Import(bufio.NewReader(strings.NewReader(strings.Replace(minimalP21, "DATA;", "DATA;"+records, 1))), nil)
		require.NoError(t, err)
		t.Cleanup(graph.Stage().Close)
		styles := nodesOfType(t, graph, rep.TextStyleWithBoxCharacteristics)
		require.Len(t, styles, 1)
		for _, want := range []struct {
			predicate sst.Node
			value     sst.Double
		}{
			{rep.Characteristics_box_width, 3.5},
			{rep.Characteristics_box_height, 2.5},
			{rep.Characteristics_box_slant_angle, 0.1},
			{rep.Characteristics_box_rotate_angle, 0.2},
		} {
			assert.Equal(t, []sst.Term{want.value}, styles[0].GetObjects(want.predicate))
		}
		fonts := nodesOfType(t, graph, rep.TextStyleForDefinedFont)
		require.Len(t, fonts, 1)
		assert.Equal(t, []sst.Term{fonts[0]}, styles[0].GetObjects(rep.TextStyle_character_appearance))
		assert.Equal(t, []sst.Term{sst.String("box")}, styles[0].GetObjects(rdfs.Label))
	})

	t.Run("text_style maps its name before its appearance", func(t *testing.T) {
		records := `
#1=COLOUR_RGB('',1.,0.,0.);
#2=TEXT_STYLE_FOR_DEFINED_FONT(#1);
#3=TEXT_STYLE('plain',#2);
`
		graph, err := Import(bufio.NewReader(strings.NewReader(strings.Replace(minimalP21, "DATA;", "DATA;"+records, 1))), nil)
		require.NoError(t, err)
		t.Cleanup(graph.Stage().Close)
		styles := nodesOfType(t, graph, rep.TextStyle)
		require.Len(t, styles, 1)
		fonts := nodesOfType(t, graph, rep.TextStyleForDefinedFont)
		require.Len(t, fonts, 1)
		assert.Equal(t, []sst.Term{fonts[0]}, styles[0].GetObjects(rep.TextStyle_character_appearance))
		assert.Equal(t, []sst.Term{sst.String("plain")}, styles[0].GetObjects(rdfs.Label))
	})
}

func TestParseMapsInvisibleItems(t *testing.T) {
	records := `
#1=CARTESIAN_POINT('',(0.,0.,0.));
#2=PRESENTATION_LAYER_ASSIGNMENT('-1','Layer -1',(#1));
#3=PRESENTATION_LAYER_ASSIGNMENT('-2','Layer -2',(#1));
#4=INVISIBILITY((#2,#3));
`
	graph, err := Import(bufio.NewReader(strings.NewReader(strings.Replace(minimalP21, "DATA;", "DATA;"+records, 1))), nil)
	require.NoError(t, err)
	t.Cleanup(graph.Stage().Close)
	invisibilities := nodesOfType(t, graph, rep.Invisibility)
	require.Len(t, invisibilities, 1)
	layers := nodesOfType(t, graph, rep.PresentationLayerAssignment)
	require.Len(t, layers, 2)
	hidden := invisibilities[0].GetObjects(rep.Invisibility_item)
	require.Len(t, hidden, 2)
	assert.ElementsMatch(t, []sst.Term{layers[0], layers[1]}, hidden)
}

func TestParseRejectsUnmappedSelectSetMembers(t *testing.T) {
	for _, tc := range []struct{ member, message string }{
		{"UNKNOWN_COUNT(3)", "SELECT UNKNOWN_COUNT has no ontology attribute mapping"},
		{"3", "SELECT SET member is not a typed value"},
		{"V_DIRECTION_COUNT($)", "SELECT V_DIRECTION_COUNT requires a literal value"},
	} {
		t.Run(tc.member, func(t *testing.T) {
			records := fmt.Sprintf("\n#1=SURFACE_STYLE_PARAMETER_LINE($,(U_DIRECTION_COUNT(2),%s));\n", tc.member)
			var messages []string
			reporter := errorReporterFunc(func(v ...interface{}) { messages = append(messages, fmt.Sprint(v...)) })
			graph, err := Import(bufio.NewReader(strings.NewReader(strings.Replace(minimalP21, "DATA;", "DATA;"+records, 1))), reporter)
			if graph != nil {
				t.Cleanup(graph.Stage().Close)
			}
			require.ErrorContains(t, err, tc.message)
			require.Len(t, messages, 1)
			assert.Contains(t, messages[0], tc.message)
			lines := nodesOfType(t, graph, rep.SurfaceStyleParameterLine)
			require.Len(t, lines, 1)
			assert.Empty(t, lines[0].GetObjects(rep.SurfaceStyleParameterLine_u_count), "do not partially map a failed SET")
		})
	}
}

func TestParseNISTSTC08ParameterLineCounts(t *testing.T) {
	path := "../../tools/pmi_analysis/others/NIST-PMI-STEP-Files/nist_stc_08_asme1_ap242-e3.stp"
	source, err := os.Open(path)
	if os.IsNotExist(err) {
		t.Skip("optional NIST fixture not available")
	}
	require.NoError(t, err)
	defer source.Close()
	graph, err := Import(bufio.NewReader(source), nil)
	require.NoError(t, err)
	t.Cleanup(graph.Stage().Close)
	lines := nodesOfType(t, graph, rep.SurfaceStyleParameterLine)
	require.Len(t, lines, 2) // STEP #9104 and #9105 each declare U(2) and V(2).
	for _, line := range lines {
		assert.Equal(t, []sst.Term{sst.IntegerOf(2)}, line.GetObjects(rep.SurfaceStyleParameterLine_u_count))
		assert.Equal(t, []sst.Term{sst.IntegerOf(2)}, line.GetObjects(rep.SurfaceStyleParameterLine_v_count))
		assert.Len(t, line.GetObjects(rep.SurfaceStyleParameterLine_style), 1)
	}
}

func TestParseSplitsTrimmingValues(t *testing.T) {
	// The numeric case reproduces #37-#41 from nist_ctc_04_asme1_ap242-e1.stp.
	for _, tc := range []struct {
		name, start, end string
		points, numbers  bool
	}{
		{"parameters", "PARAMETER_VALUE(-250.0)", "PARAMETER_VALUE(250.0)", false, true},
		{"points", "#43", "#44", true, false},
		{"mixed", "#43,PARAMETER_VALUE(-250.0)", "PARAMETER_VALUE(250.0),#44", true, true},
		{"integer parameters", "PARAMETER_VALUE(-250)", "PARAMETER_VALUE(250)", false, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			preference := "PARAMETER"
			if tc.points && !tc.numbers {
				preference = "CARTESIAN"
			}
			records := fmt.Sprintf(`
#37=CARTESIAN_POINT('',(0.0,0.0,0.0));
#38=DIRECTION('',(1.0,0.0,0.0));
#39=VECTOR('',#38,1.0);
#40=LINE('',#37,#39);
#41=TRIMMED_CURVE('no 602524',#40,(%s),(%s),.T.,.%s.);
#43=CARTESIAN_POINT('start',(-250.0,0.0,0.0));
#44=CARTESIAN_POINT('end',(250.0,0.0,0.0));
`, tc.start, tc.end, preference)
			source := strings.Replace(minimalP21, "DATA;", "DATA;"+records, 1)
			graph, err := Import(bufio.NewReader(strings.NewReader(source)), nil)
			require.NoError(t, err)
			t.Cleanup(graph.Stage().Close)
			curves := nodesOfType(t, graph, rep.TrimmedCurve)
			require.Len(t, curves, 1)
			for _, trim := range []struct {
				point, parameter sst.Node
				label            string
				value            sst.Double
			}{
				{rep.Trim1, rep.Trim1Parameter, "start", -250},
				{rep.Trim2, rep.Trim2Parameter, "end", 250},
			} {
				points := curves[0].GetObjects(trim.point)
				if tc.points {
					require.Len(t, points, 1)
					point, ok := points[0].(sst.IBNode)
					require.True(t, ok)
					assert.True(t, nodeHasType(point, rep.CartesianPoint))
					assert.Contains(t, point.GetObjects(rdfs.Label), sst.String(trim.label))
				} else {
					assert.Empty(t, points)
				}
				numbers := curves[0].GetObjects(trim.parameter)
				if tc.numbers {
					assert.Equal(t, []sst.Term{trim.value}, numbers)
				} else {
					assert.Empty(t, numbers)
				}
			}
			report, err := validate.Validate(graph.Stage())
			require.NoError(t, err)
			for _, findings := range report.Findings {
				for _, finding := range findings {
					if finding.P == "rep:trim1" || finding.P == "rep:trim2" ||
						finding.P == "rep:trim1Parameter" || finding.P == "rep:trim2Parameter" {
						t.Errorf("unexpected trimming diagnostic: %+v", finding)
					}
				}
			}
		})
	}
}

func TestParseSplitsStyleSizes(t *testing.T) {
	for _, style := range []struct {
		entity        string
		class         sst.Elementer
		literal, node sst.Node
	}{
		{"CURVE_STYLE", rep.CurveStyle, rep.CurveWidth, rep.CurveWidth_node},
		{"POINT_STYLE", rep.PointStyle, rep.PointStyle_marker_size, rep.PointStyle_marker_size_node},
	} {
		t.Run(style.entity, func(t *testing.T) {
			for _, tc := range []struct {
				name, width string
				nodeType    sst.Elementer
				literal     sst.Term
			}{
				{"quantity", "#2", qau.Length, nil},
				{"predefined size", "#3", rep.PreDefinedSize, nil},
				{"numeric literal", "POSITIVE_LENGTH_MEASURE(0.1)", nil, sst.Double(0.1)},
				{"descriptive literal", "DESCRIPTIVE_MEASURE('thin')", nil, sst.String("thin")},
				{"absent", "$", nil, nil},
			} {
				t.Run(tc.name, func(t *testing.T) {
					records := fmt.Sprintf(`
#1=(LENGTH_UNIT() NAMED_UNIT(*) SI_UNIT(.MILLI.,.METRE.));
#2=LENGTH_MEASURE_WITH_UNIT(POSITIVE_LENGTH_MEASURE(0.1),#1);
#3=PRE_DEFINED_SIZE('thin');
#4=%s('style',$,%s,$);
`, style.entity, tc.width)
					graph, err := Import(bufio.NewReader(strings.NewReader(strings.Replace(minimalP21, "DATA;", "DATA;"+records, 1))), nil)
					require.NoError(t, err)
					t.Cleanup(graph.Stage().Close)
					styles := nodesOfType(t, graph, style.class)
					require.Len(t, styles, 1)
					if tc.nodeType != nil {
						assert.Empty(t, styles[0].GetObjects(style.literal))
						values := styles[0].GetObjects(style.node)
						require.Len(t, values, 1)
						value, ok := values[0].(sst.IBNode)
						require.True(t, ok)
						assert.True(t, nodeHasType(value, tc.nodeType))
						if tc.name == "quantity" {
							assert.Equal(t, []sst.Term{sst.Double(0.1)}, value.GetObjects(qau.MilliMetre))
						} else {
							assert.Contains(t, value.GetObjects(rdfs.Label), sst.String("thin"))
						}
					} else {
						assert.Empty(t, styles[0].GetObjects(style.node))
						if tc.literal == nil {
							assert.Empty(t, styles[0].GetObjects(style.literal))
						} else {
							assert.Equal(t, []sst.Term{tc.literal}, styles[0].GetObjects(style.literal))
						}
					}
					report, err := validate.Validate(graph.Stage())
					require.NoError(t, err)
					for _, findings := range report.Findings {
						for _, finding := range findings {
							if finding.P == "rep:curveWidth" || finding.P == "rep:curveWidth_node" ||
								finding.P == "rep:pointStyle_marker_size" || finding.P == "rep:pointStyle_marker_size_node" {
								t.Errorf("unexpected size diagnostic: %+v", finding)
							}
						}
					}
				})
			}
		})
	}
}

func TestParsePointStyleMarkers(t *testing.T) {
	for _, tc := range []struct {
		marker string
		want   sst.Elementer
	}{
		{"MARKER_TYPE(.DOT.)", rep.MarkerType_dot},
		{"MARKER_TYPE(.X.)", rep.MarkerType_x},
		{"MARKER_TYPE(.PLUS.)", rep.MarkerType_plus},
		{"MARKER_TYPE(.ASTERISK.)", rep.MarkerType_asterisk},
		{"MARKER_TYPE(.RING.)", rep.MarkerType_ring},
		{"MARKER_TYPE(.SQUARE.)", rep.MarkerType_square},
		{"MARKER_TYPE(.TRIANGLE.)", rep.MarkerType_triangle},
		{"#2", rep.PreDefinedPointMarkerSymbol},
		{"$", nil},
		{"MARKER_TYPE(.UNKNOWN.)", nil},
		{"MARKER_TYPE(.T.)", nil},
	} {
		t.Run(tc.marker, func(t *testing.T) {
			records := fmt.Sprintf("\n#1=POINT_STYLE('',%s,POSITIVE_LENGTH_MEASURE(3.),$);\n#2=PRE_DEFINED_POINT_MARKER_SYMBOL('dot');\n", tc.marker)
			graph, err := Import(bufio.NewReader(strings.NewReader(strings.Replace(minimalP21, "DATA;", "DATA;"+records, 1))), nil)
			require.NoError(t, err)
			t.Cleanup(graph.Stage().Close)
			styles := nodesOfType(t, graph, rep.PointStyle)
			require.Len(t, styles, 1)
			markers := styles[0].GetObjects(rep.PointStyle_marker)
			if tc.want == nil {
				assert.Empty(t, markers)
				return
			}
			require.Len(t, markers, 1)
			marker, ok := markers[0].(sst.IBNode)
			require.True(t, ok)
			if tc.marker == "#2" {
				assert.True(t, nodeHasType(marker, tc.want))
			} else {
				assert.True(t, marker.Is(tc.want))
			}
			assert.Empty(t, nodesOfType(t, graph, ssmeta.DefinedType))
			assert.Empty(t, nodesOfType(t, graph, ssmeta.EnumerationValue))
		})
	}
}

func TestParseNISTCTC01PointStyles(t *testing.T) {
	path := os.Getenv("SST_P21_POINT_STYLE_FIXTURE")
	if path == "" {
		t.Skip("set SST_P21_POINT_STYLE_FIXTURE to nist_ctc_01_asme1_rd.stp")
	}
	input, err := os.Open(path)
	require.NoError(t, err)
	t.Cleanup(func() { input.Close() })
	graph, err := Import(bufio.NewReader(input), nil)
	require.NoError(t, err)
	t.Cleanup(graph.Stage().Close)
	styles := nodesOfType(t, graph, rep.PointStyle)
	require.Len(t, styles, 22)
	for _, style := range styles {
		assert.Equal(t, []sst.Term{sst.Double(3)}, style.GetObjects(rep.PointStyle_marker_size))
		assert.Empty(t, style.GetObjects(rep.PointStyle_marker_size_node))
		assert.Len(t, style.GetObjects(rep.PointStyle_marker_colour), 1)
		markers := style.GetObjects(rep.PointStyle_marker)
		require.Len(t, markers, 1)
		marker, ok := markers[0].(sst.IBNode)
		require.True(t, ok)
		assert.True(t, marker.Is(rep.MarkerType_plus))
	}
	report, err := validate.Validate(graph.Stage())
	require.NoError(t, err)
	errors := 0
	for _, findings := range report.Findings {
		for _, finding := range findings {
			if finding.Level == "error" {
				errors++
			}
			if finding.P == "rep:pointStyle_marker_size" || finding.P == "rep:pointStyle_marker_size_node" {
				t.Errorf("unexpected marker-size diagnostic: %+v", finding)
			}
		}
	}
	t.Logf("22 literal marker sizes, colour links and PLUS markers preserved; %d other validation errors", errors)
}

func TestParseNISTCTC04TrimmingAndWidths(t *testing.T) {
	path := os.Getenv("SST_P21_TRIMMING_FIXTURE")
	if path == "" {
		t.Skip("set SST_P21_TRIMMING_FIXTURE to nist_ctc_04_asme1_ap242-e1.stp")
	}
	input, err := os.Open(path)
	require.NoError(t, err)
	t.Cleanup(func() { input.Close() })
	graph, err := Import(bufio.NewReader(input), nil)
	require.NoError(t, err)
	t.Cleanup(graph.Stage().Close)
	curves := nodesOfType(t, graph, rep.TrimmedCurve)
	require.Len(t, curves, 139)
	for _, curve := range curves {
		assert.Empty(t, curve.GetObjects(rep.Trim1))
		assert.Empty(t, curve.GetObjects(rep.Trim2))
		for _, predicate := range []sst.Node{rep.Trim1Parameter, rep.Trim2Parameter} {
			values := curve.GetObjects(predicate)
			require.Len(t, values, 1)
			assert.IsType(t, sst.Double(0), values[0])
		}
	}
	styles := nodesOfType(t, graph, rep.CurveStyle)
	require.Len(t, styles, 3)
	literalWidths, nodeWidths := 0, 0
	for _, style := range styles {
		fonts := style.GetObjects(rep.CurveFont)
		require.Len(t, fonts, 1)
		font, ok := fonts[0].(sst.IBNode)
		require.True(t, ok)
		assert.True(t, font.Is(rep.DraughtingPreDefinedCurveFont_continuous))
		literals, nodes := style.GetObjects(rep.CurveWidth), style.GetObjects(rep.CurveWidth_node)
		require.Equal(t, 1, len(literals)+len(nodes))
		for _, value := range literals {
			assert.Equal(t, sst.Double(0.1), value)
			literalWidths++
		}
		for _, value := range nodes {
			quantity, ok := value.(sst.IBNode)
			require.True(t, ok)
			assert.True(t, nodeHasType(quantity, qau.Length))
			assert.Equal(t, []sst.Term{sst.Double(0.1)}, quantity.GetObjects(qau.MilliMetre))
			nodeWidths++
		}
	}
	assert.Equal(t, 2, literalWidths)
	assert.Equal(t, 1, nodeWidths)
	report, err := validate.Validate(graph.Stage())
	require.NoError(t, err)
	errors := 0
	for _, findings := range report.Findings {
		for _, finding := range findings {
			if finding.Level == "error" {
				errors++
			}
			if finding.P == "rep:trim1" || finding.P == "rep:trim2" ||
				finding.P == "rep:trim1Parameter" || finding.P == "rep:trim2Parameter" ||
				finding.P == "rep:curveWidth" || finding.P == "rep:curveWidth_node" {
				t.Errorf("unexpected trimming/width diagnostic: %+v", finding)
			}
		}
	}
	t.Logf("139 trimmed curves retain 278 bounds; 2 literal widths and 1 quantity width preserved; no trimming/width diagnostics; %d other errors", errors)
}

const multilineHeaderStringP21 = "ISO-10303-21;\n" +
	"HEADER;\n" +
	"FILE_DESCRIPTION(('wrapped header stri\r\nng'), '2;1');\n" +
	"FILE_NAME('demo', '2003-12-27T11:57:53', ('SST'), ('SST'), ' ', 'SST', ' ');\n" +
	"FILE_SCHEMA (('AUTOMOTIVE_DESIGN { 1 0 10303 214 2 1 1}'));\n" +
	"ENDSEC;\n" +
	"DATA;\n" +
	"ENDSEC;\n" +
	"END-ISO-10303-21;\n"

const productDefinitionFormationWithSpecifiedSourceP21 = `ISO-10303-21;
HEADER;
FILE_DESCRIPTION(('minimal product chain'), '2;1');
FILE_NAME('demo', '2003-12-27T11:57:53', ('SST'), ('SST'), ' ', 'SST', ' ');
FILE_SCHEMA (('AP242_MANAGED_MODEL_BASED_3D_ENGINEERING_MIM_LF { 1 0 10303 442 1 1 4}'));
ENDSEC;
DATA;
#1=APPLICATION_CONTEXT('');
#2=PRODUCT_CONTEXT('',#1,'mechanical');
#3=PRODUCT('part-1','Part 1','demo part',(#2));
#4=PRODUCT_DEFINITION_FORMATION_WITH_SPECIFIED_SOURCE('v1','version comment',#3,.NOT_KNOWN.);
#5=PRODUCT_DEFINITION_CONTEXT('',#1,'design');
#6=PRODUCT_DEFINITION('view-1','view comment',#4,#5);
#7=PRODUCT_RELATED_PRODUCT_CATEGORY('','',(#3));
ENDSEC;
END-ISO-10303-21;
`

const shapeAspectOfProductDefinitionShapeP21 = `ISO-10303-21;
HEADER;
FILE_DESCRIPTION(('minimal shape aspect chain'), '2;1');
FILE_NAME('demo', '2003-12-27T11:57:53', ('SST'), ('SST'), ' ', 'SST', ' ');
FILE_SCHEMA (('AP242_MANAGED_MODEL_BASED_3D_ENGINEERING_MIM_LF { 1 0 10303 442 1 1 4}'));
ENDSEC;
DATA;
#1=APPLICATION_CONTEXT('');
#2=PRODUCT_CONTEXT('',#1,'mechanical');
#3=PRODUCT('part-1','Part 1','demo part',(#2));
#4=PRODUCT_DEFINITION_FORMATION_WITH_SPECIFIED_SOURCE('v1','version comment',#3,.NOT_KNOWN.);
#5=PRODUCT_DEFINITION_CONTEXT('',#1,'design');
#6=PRODUCT_DEFINITION('view-1','view comment',#4,#5);
#7=PRODUCT_RELATED_PRODUCT_CATEGORY('','',(#3));
#8=PRODUCT_DEFINITION_SHAPE('','',#6);
#9=SHAPE_ASPECT('feature','feature comment',#8,.T.);
ENDSEC;
END-ISO-10303-21;
`

const twoProductCategoriesP21 = `ISO-10303-21;
HEADER;
FILE_DESCRIPTION(('product in two categories'), '2;1');
FILE_NAME('demo', '2003-12-27T11:57:53', ('SST'), ('SST'), ' ', 'SST', ' ');
FILE_SCHEMA (('AP242_MANAGED_MODEL_BASED_3D_ENGINEERING_MIM_LF { 1 0 10303 442 1 1 4}'));
ENDSEC;
DATA;
#1=APPLICATION_CONTEXT('');
#2=PRODUCT_CONTEXT('',#1,'mechanical');
#3=PRODUCT('part-1','Part 1','demo part',(#2));
#4=PRODUCT_DEFINITION_FORMATION('v1','version comment',#3);
#5=PRODUCT_DEFINITION_CONTEXT('',#1,'design');
#6=PRODUCT_DEFINITION('view-1','view comment',#4,#5);
#7=PRODUCT_RELATED_PRODUCT_CATEGORY('part','',(#3));
#8=PRODUCT_RELATED_PRODUCT_CATEGORY('detail','',(#3));
ENDSEC;
END-ISO-10303-21;
`

const sharedUncertaintyMeasureP21 = `ISO-10303-21;
HEADER;
FILE_DESCRIPTION(('one uncertainty measure in two contexts'), '2;1');
FILE_NAME('demo', '2000-02-04T09:49:14', ('SST'), ('SST'), ' ', 'SST', ' ');
FILE_SCHEMA (('AUTOMOTIVE_DESIGN { 1 0 10303 214 0 1 1 1 }'));
ENDSEC;
DATA;
#1=(NAMED_UNIT(*) PLANE_ANGLE_UNIT() SI_UNIT($,.RADIAN.));
#2=(NAMED_UNIT(*) SI_UNIT($,.STERADIAN.) SOLID_ANGLE_UNIT());
#3=(LENGTH_UNIT() NAMED_UNIT(*) SI_UNIT(.MILLI.,.METRE.));
#4=UNCERTAINTY_MEASURE_WITH_UNIT(LENGTH_MEASURE(0.02),#3,'distance_accuracy_value','CATIA V4');
#5=(GEOMETRIC_REPRESENTATION_CONTEXT(3) GLOBAL_UNCERTAINTY_ASSIGNED_CONTEXT((#4)) GLOBAL_UNIT_ASSIGNED_CONTEXT((#1,#2,#3)) REPRESENTATION_CONTEXT('FRONT','SPACE DETAIL'));
#6=(GEOMETRIC_REPRESENTATION_CONTEXT(3) GLOBAL_UNCERTAINTY_ASSIGNED_CONTEXT((#4)) GLOBAL_UNIT_ASSIGNED_CONTEXT((#1,#2,#3)) REPRESENTATION_CONTEXT('REAR','SPACE DETAIL'));
ENDSEC;
END-ISO-10303-21;
`

const occurrenceWithReferenceDesignatorP21 = `ISO-10303-21;
HEADER;
FILE_DESCRIPTION(('occurrence whose reference designator repeats its id'), '2;1');
FILE_NAME('demo', '2003-12-27T11:57:53', ('SST'), ('SST'), ' ', 'SST', ' ');
FILE_SCHEMA (('AP242_MANAGED_MODEL_BASED_3D_ENGINEERING_MIM_LF { 1 0 10303 442 1 1 4}'));
ENDSEC;
DATA;
#1=APPLICATION_CONTEXT('');
#2=PRODUCT_CONTEXT('',#1,'mechanical');
#3=PRODUCT_DEFINITION_CONTEXT('',#1,'design');
#4=PRODUCT('asm-1','Assembly 1','demo assembly',(#2));
#5=PRODUCT_DEFINITION_FORMATION('v1','',#4);
#6=PRODUCT_DEFINITION('view-1','',#5,#3);
#7=PRODUCT_RELATED_PRODUCT_CATEGORY('assembly','',(#4));
#8=PRODUCT('part-1','Part 1','demo part',(#2));
#9=PRODUCT_DEFINITION_FORMATION('v1','',#8);
#10=PRODUCT_DEFINITION('view-1','',#9,#3);
#11=PRODUCT_RELATED_PRODUCT_CATEGORY('part','',(#8));
#12=NEXT_ASSEMBLY_USAGE_OCCURRENCE('1','','',#6,#10,'1');
ENDSEC;
END-ISO-10303-21;
`

const toleranceValueWithMeasureUnitsP21 = `ISO-10303-21;
HEADER;
FILE_DESCRIPTION(('minimal tolerance value'), '2;1');
FILE_NAME('demo', '2003-12-27T11:57:53', ('SST'), ('SST'), ' ', 'SST', ' ');
FILE_SCHEMA (('AP242_MANAGED_MODEL_BASED_3D_ENGINEERING_MIM_LF { 1 0 10303 442 1 1 4}'));
ENDSEC;
DATA;
#1=(LENGTH_UNIT() NAMED_UNIT(*) SI_UNIT(.MILLI.,.METRE.));
#2=MEASURE_WITH_UNIT(LENGTH_MEASURE(-0.1),#1);
#3=MEASURE_WITH_UNIT(LENGTH_MEASURE(0.1),#1);
#4=TOLERANCE_VALUE(#2,#3);
ENDSEC;
END-ISO-10303-21;
`

const toleranceValueWithConversionBasedUnitP21 = `ISO-10303-21;
HEADER;
FILE_DESCRIPTION(('conversion based tolerance value'), '2;1');
FILE_NAME('demo', '2003-12-27T11:57:53', ('SST'), ('SST'), ' ', 'SST', ' ');
FILE_SCHEMA (('AP242_MANAGED_MODEL_BASED_3D_ENGINEERING_MIM_LF { 1 0 10303 442 1 1 4}'));
ENDSEC;
DATA;
#1=(LENGTH_UNIT() NAMED_UNIT(*) SI_UNIT(.MILLI.,.METRE.));
#2=LENGTH_MEASURE_WITH_UNIT(LENGTH_MEASURE(25.4),#1);
#3=DIMENSIONAL_EXPONENTS(1.,0.,0.,0.,0.,0.,0.);
#4=(CONVERSION_BASED_UNIT('inch',#2) LENGTH_UNIT() NAMED_UNIT(#3));
#5=LENGTH_MEASURE_WITH_UNIT(LENGTH_MEASURE(-0.005),#4);
#6=LENGTH_MEASURE_WITH_UNIT(LENGTH_MEASURE(0.005),#4);
#7=TOLERANCE_VALUE(#5,#6);
ENDSEC;
END-ISO-10303-21;
`

const dimensionalLocationP21 = `ISO-10303-21;
HEADER;
FILE_DESCRIPTION(('dimensional location between two shape aspects'), '2;1');
FILE_NAME('demo', '2000-06-06T17:27:49', ('SST'), ('SST'), ' ', 'SST', ' ');
FILE_SCHEMA (('AUTOMOTIVE_DESIGN { 1 0 10303 214 0 1 1 1 }'));
ENDSEC;
DATA;
#1=APPLICATION_CONTEXT('');
#2=PRODUCT_CONTEXT('',#1,'mechanical');
#3=PRODUCT_DEFINITION_CONTEXT('',#1,'design');
#4=PRODUCT('part-1','Part 1','demo part',(#2));
#5=PRODUCT_DEFINITION_FORMATION('v1','',#4);
#6=PRODUCT_DEFINITION('view-1','',#5,#3);
#7=PRODUCT_DEFINITION_SHAPE('','',#6);
#8=SHAPE_ASPECT('','end 1',#7,.T.);
#9=SHAPE_ASPECT('','end 2',#7,.T.);
#10=DIMENSIONAL_LOCATION('','',#8,#9);
ENDSEC;
END-ISO-10303-21;
`

const complexUncertaintyMeasureP21 = `ISO-10303-21;
HEADER;
FILE_DESCRIPTION(('complex uncertainty measure'), '2;1');
FILE_NAME('demo', '2000-02-04T09:49:14', ('SST'), ('SST'), ' ', 'SST', ' ');
FILE_SCHEMA (('AUTOMOTIVE_DESIGN { 1 0 10303 214 0 1 1 1 }'));
ENDSEC;
DATA;
#14=(LENGTH_UNIT()NAMED_UNIT(*)SI_UNIT(.MILLI.,.METRE.));
#15=(LENGTH_MEASURE_WITH_UNIT()MEASURE_WITH_UNIT(LENGTH_MEASURE(0.100000000000),#14)UNCERTAINTY_MEASURE_WITH_UNIT('DISTANCE_ACCURACY_VALUE',' '));
#18=(GEOMETRIC_REPRESENTATION_CONTEXT(3)GLOBAL_UNCERTAINTY_ASSIGNED_CONTEXT((#15))GLOBAL_UNIT_ASSIGNED_CONTEXT((#14))REPRESENTATION_CONTEXT('','external'));
ENDSEC;
END-ISO-10303-21;
`

func TestParseCollapsesSingleQuantityShapeDimension(t *testing.T) {
	const records = `#10=DIMENSIONAL_LOCATION('linear distance','',#8,#9);
#11=DIMENSIONAL_CHARACTERISTIC_REPRESENTATION(#10,#12);
#12=SHAPE_DIMENSION_REPRESENTATION('',(#13,#14),#15);
#13=MEASURE_REPRESENTATION_ITEM('nominal value',LENGTH_MEASURE(75.),#16);
#14=DESCRIPTIVE_REPRESENTATION_ITEM('dimensional note','theoretical');
#15=REPRESENTATION_CONTEXT('dimension context','');
#16=(LENGTH_UNIT() NAMED_UNIT(*) SI_UNIT(.MILLI.,.METRE.));
#17=REPRESENTATION('shared context',(#18),#15);
#18=CARTESIAN_POINT('',(0.,0.,0.));`
	for _, tc := range []struct {
		name              string
		from, to          string
		collapse          bool
		withoutNote       bool
		extra             string
		metadataType      sst.Elementer
		metadataPredicate sst.Node
	}{
		{name: "theoretical length", collapse: true},
		{name: "reversed item order", from: "(#13,#14)", to: "(#14,#13)", collapse: true},
		{
			name:     "complex measure from NIST",
			from:     "MEASURE_REPRESENTATION_ITEM('nominal value',LENGTH_MEASURE(75.),#16)",
			to:       "(LENGTH_MEASURE_WITH_UNIT() MEASURE_REPRESENTATION_ITEM() MEASURE_WITH_UNIT(POSITIVE_LENGTH_MEASURE(75.),#16) REPRESENTATION_ITEM('nominal value'))",
			collapse: true,
		},
		{name: "dimensional size", from: "DIMENSIONAL_LOCATION('linear distance','',#8,#9)", to: "DIMENSIONAL_SIZE(#8,'linear distance')", collapse: true},
		{name: "other representation", from: "SHAPE_DIMENSION_REPRESENTATION", to: "SHAPE_REPRESENTATION"},
		{name: "named representation", from: "SHAPE_DIMENSION_REPRESENTATION(''", to: "SHAPE_DIMENSION_REPRESENTATION('keep this'"},
		{name: "other note", from: "'theoretical'", to: "'reference'"},
		{name: "other note meaning", from: "'dimensional note'", to: "'other note'"},
		{name: "quantity without note", withoutNote: true, collapse: true},
		{name: "dimensional size without note", withoutNote: true, from: "DIMENSIONAL_LOCATION('linear distance','',#8,#9)", to: "DIMENSIONAL_SIZE(#8,'linear distance')", collapse: true},
		{name: "named single quantity representation", withoutNote: true, from: "SHAPE_DIMENSION_REPRESENTATION(''", to: "SHAPE_DIMENSION_REPRESENTATION('keep this'"},
		{name: "shared single quantity representation", withoutNote: true, extra: "#20=DIMENSIONAL_CHARACTERISTIC_REPRESENTATION(#10,#12);"},
		{name: "single geometric item", withoutNote: true, from: "(#13)", to: "(#19)", extra: "#19=CARTESIAN_POINT('',(1.,2.,3.));"},
		{name: "single quantity metadata", withoutNote: true, extra: "#20=ID_ATTRIBUTE('keep metadata',#12);", metadataType: rep.ShapeDimensionRepresentation, metadataPredicate: sso.ID},
		{name: "geometric item", from: "(#13,#14)", to: "(#13,#14,#18)"},
		{name: "two quantities", from: "(#13,#14)", to: "(#13,#14,#19)", collapse: false},
		{name: "shared representation", from: "#17=REPRESENTATION", to: "#20=DIMENSIONAL_CHARACTERISTIC_REPRESENTATION(#10,#12);\n#17=REPRESENTATION"},
		{name: "shared note", from: "(#18)", to: "(#18,#14)"},
		{name: "shared quantity", from: "(#18)", to: "(#18,#13)"},
		{name: "representation ID", extra: "#20=ID_ATTRIBUTE('keep metadata',#12);", metadataType: rep.ShapeDimensionRepresentation, metadataPredicate: sso.ID},
		{name: "representation name", extra: "#20=NAME_ATTRIBUTE('keep metadata',#12);", metadataType: rep.ShapeDimensionRepresentation, metadataPredicate: rdfs.Label},
		{name: "representation description", extra: "#20=DESCRIPTION_ATTRIBUTE('keep metadata',#12);", metadataType: rep.ShapeDimensionRepresentation, metadataPredicate: rdfs.Comment},
		{name: "note ID", extra: "#20=ID_ATTRIBUTE('keep metadata',#14);", metadataType: rep.DescriptiveRepresentationItem, metadataPredicate: sso.ID},
		{name: "note name", extra: "#20=NAME_ATTRIBUTE('keep metadata',#14);", metadataType: rep.DescriptiveRepresentationItem, metadataPredicate: rdfs.Label},
		{name: "note description", extra: "#20=DESCRIPTION_ATTRIBUTE('keep metadata',#14);", metadataType: rep.DescriptiveRepresentationItem, metadataPredicate: rdfs.Comment},
	} {
		t.Run(tc.name, func(t *testing.T) {
			data := records + "\n" + tc.extra
			if tc.withoutNote {
				data = strings.Replace(data, "(#13,#14)", "(#13)", 1)
				data = strings.Replace(data, "#14=DESCRIPTIVE_REPRESENTATION_ITEM('dimensional note','theoretical');", "", 1)
			}
			if tc.from != "" {
				data = strings.Replace(data, tc.from, tc.to, 1)
			}
			if tc.name == "two quantities" {
				data += "\n#19=MEASURE_REPRESENTATION_ITEM('other value',LENGTH_MEASURE(20.),#16);"
			}
			source := strings.Replace(dimensionalLocationP21, "#10=DIMENSIONAL_LOCATION('','',#8,#9);", data, 1)
			graph, err := Import(bufio.NewReader(strings.NewReader(source)), log.New(io.Discard, "", 0))
			require.NoError(t, err)
			t.Cleanup(graph.Stage().Close)

			quantity := nodeOfTypeWithLiteral(t, graph, qau.Length, rdfs.Label, sst.String("nominal value"))
			require.NotNil(t, quantity)
			assert.Equal(t, []sst.Term{sst.Double(75)}, quantity.GetObjects(qau.MilliMetre))
			assert.True(t, hasObject(quantity, rdf.Type, rep.MeasureRepresentationItem))
			assert.Equal(t, tc.collapse && !tc.withoutNote, hasObject(quantity, rdf.Type, lci.TheoreticalExactQuantity))
			require.Len(t, nodesOfType(t, graph, rep.RepresentationContext), 1, "keep the shared context")

			var dimension sst.IBNode
			require.NoError(t, graph.ForIRINodes(func(node sst.IBNode) error {
				if len(node.GetObjects(sso.DimensionalCharacteristicValue)) != 0 {
					require.Nil(t, dimension)
					dimension = node
				}
				return nil
			}))
			require.NotNil(t, dimension)
			links := dimension.GetObjects(sso.DimensionalCharacteristicValue)
			require.Len(t, links, 1)
			if tc.collapse {
				assert.True(t, links[0] == quantity, "the dimension must point directly to its quantity")
				assert.Zero(t, len(nodesOfType(t, graph, rep.ShapeDimensionRepresentation)))
				assert.Zero(t, len(nodesOfType(t, graph, rep.DescriptiveRepresentationItem)))
			} else {
				representation, ok := links[0].(sst.IBNode)
				require.True(t, ok)
				if tc.name != "single geometric item" {
					assert.Contains(t, representation.GetObjects(rep.Item), quantity)
				}
				assert.NotEmpty(t, representation.GetObjects(rep.ContextOfItems))
				if tc.metadataType != nil {
					annotated := nodeOfTypeWithLiteral(t, graph, tc.metadataType, tc.metadataPredicate, sst.String("keep metadata"))
					require.NotNil(t, annotated, "keep attached BASIC_ATTRIBUTE metadata")
					if hasObject(annotated, rdf.Type, rep.ShapeDimensionRepresentation) {
						assert.Equal(t, representation, annotated)
					} else {
						assert.Contains(t, representation.GetObjects(rep.Item), annotated)
						assert.True(t, annotated.CheckTriple(rdfs.Label, sst.String("dimensional note")))
						assert.True(t, annotated.CheckTriple(rdfs.Comment, sst.String("theoretical")))
					}
				}
			}
			if !strings.HasPrefix(tc.name, "dimensional size") {
				assert.True(t, hasObject(dimension, rdfs.SubPropertyOf, sso.DimensionalLocation))
				assert.True(t, dimension.CheckTriple(rdfs.Label, sst.String("linear distance")))
				start := nodeOfTypeWithLiteral(t, graph, sso.ShapeElement, rdfs.Comment, sst.String("end 1"))
				end := nodeOfTypeWithLiteral(t, graph, sso.ShapeElement, rdfs.Comment, sst.String("end 2"))
				require.NotNil(t, start)
				require.NotNil(t, end)
				assert.True(t, end.CheckTriple(dimension, start), "keep the ontology-mapped range/domain direction")
			} else {
				assert.True(t, hasObject(dimension, rdf.Type, sso.DimensionalSize))
				shape := nodeOfTypeWithLiteral(t, graph, sso.ShapeElement, rdfs.Comment, sst.String("end 1"))
				require.NotNil(t, shape)
				assert.True(t, dimension.CheckTriple(lci.PartOf, shape))
			}
		})
	}
}

func TestParseNISTCTC04TheoreticalDimensions(t *testing.T) {
	input, err := os.Open("../../tools/pmi_analysis/others/NIST-PMI-STEP-Files/nist_ctc_04_asme1_ap242-e1.stp")
	if os.IsNotExist(err) {
		t.Skip("optional NIST CTC04 fixture not available")
	}
	require.NoError(t, err)
	t.Cleanup(func() { input.Close() })
	graph, err := Import(bufio.NewReader(input), nil)
	require.NoError(t, err)
	t.Cleanup(graph.Stage().Close)

	// Only #18991 and #20324 qualify their quantities; the other eight collapse without qualification.
	quantities := nodesOfType(t, graph, lci.TheoreticalExactQuantity)
	require.Len(t, quantities, 2)
	assert.Empty(t, nodesOfType(t, graph, rep.ShapeDimensionRepresentation))
	assert.Nil(t, nodeOfTypeWithLiteral(t, graph, rep.DescriptiveRepresentationItem, rdfs.Comment, sst.String("theoretical")))
	var values []sst.Term
	for _, quantity := range quantities {
		assert.True(t, hasObject(quantity, rdf.Type, qau.Length))
		assert.True(t, hasObject(quantity, rdf.Type, rep.MeasureRepresentationItem))
		assert.True(t, quantity.CheckTriple(rdfs.Label, sst.String("nominal value")))
		millimetres := quantity.GetObjects(qau.MilliMetre)
		require.Len(t, millimetres, 1)
		values = append(values, millimetres[0])

		var dimensions []sst.IBNode
		require.NoError(t, graph.ForIRINodes(func(node sst.IBNode) error {
			if node.CheckTriple(sso.DimensionalCharacteristicValue, quantity) {
				dimensions = append(dimensions, node)
			}
			return nil
		}))
		require.Len(t, dimensions, 1)
		dimension := dimensions[0]
		assert.Equal(t, []sst.Term{quantity}, dimension.GetObjects(sso.DimensionalCharacteristicValue))
		if millimetres[0] == sst.Double(75) {
			assert.True(t, hasObject(dimension, rdfs.SubPropertyOf, sso.DimensionalLocation))
			assert.True(t, dimension.CheckTriple(rdfs.Label, sst.String("linear distance")))
			start := nodeOfTypeWithLiteral(t, graph, sso.CompositeShapeElement, sso.ID, sst.String("SA #18969"))
			end := nodeOfTypeWithLiteral(t, graph, sso.CompositeShapeElement, sso.ID, sst.String("SA #18979"))
			require.NotNil(t, start)
			require.NotNil(t, end)
			assert.True(t, end.CheckTriple(dimension, start))
		} else {
			assert.True(t, hasObject(dimension, rdf.Type, sso.DimensionalSize))
			assert.True(t, dimension.CheckTriple(rdfs.Label, sst.String("diameter")))
			shape := nodeOfTypeWithLiteral(t, graph, sso.CompositeShapeElement, sso.ID, sst.String("SA #20304"))
			require.NotNil(t, shape)
			assert.True(t, dimension.CheckTriple(lci.PartOf, shape))
		}
	}
	assert.ElementsMatch(t, []sst.Term{sst.Double(75), sst.Double(10)}, values)
}

func TestParseNISTSTC06SingleQuantityDimensions(t *testing.T) {
	input, err := os.Open("testdata/nist_stc_06_asme1_ap242-e3.stp")
	if os.IsNotExist(err) {
		t.Skip("optional NIST STC06 fixture not available")
	}
	require.NoError(t, err)
	t.Cleanup(func() { input.Close() })
	graph, err := Import(bufio.NewReader(input), nil)
	require.NoError(t, err)
	t.Cleanup(graph.Stage().Close)

	assert.Len(t, nodesOfType(t, graph, rep.ShapeDimensionRepresentation), 2, "retain auxiliary and controlled-radius notes")
	assert.Empty(t, nodesOfType(t, graph, lci.TheoreticalExactQuantity))
	var directDimensions int
	var diameter sst.IBNode
	require.NoError(t, graph.ForIRINodes(func(node sst.IBNode) error {
		for _, object := range node.GetObjects(sso.DimensionalCharacteristicValue) {
			quantity, ok := object.(sst.IBNode)
			if !ok || !hasObject(quantity, rdf.Type, qau.Length) {
				continue
			}
			directDimensions++
			assert.True(t, quantity.CheckTriple(rdfs.Label, sst.String("nominal value")))
			assert.Len(t, quantity.GetObjects(qau.Inch), 1)
			assert.Len(t, quantity.GetObjects(rep.ValueFormatTypeQualifier), 1)
			if quantity.CheckTriple(qau.Inch, sst.Double(0.4)) {
				diameter = node
				assert.True(t, quantity.CheckTriple(rep.ValueFormatTypeQualifier, sst.String("NR2 1.2")))
				assert.True(t, hasObject(quantity, rdf.Type, rep.MeasureRepresentationItem))
			}
		}
		return nil
	}))
	assert.Equal(t, 15, directDimensions)
	require.NotNil(t, diameter)
	assert.True(t, hasObject(diameter, rdf.Type, sso.DimensionalSize))
	assert.True(t, diameter.CheckTriple(rdfs.Label, sst.String("diameter")))
	assert.Len(t, diameter.GetObjects(lci.PartOf), 1)
}

const flatnessToleranceP21 = `ISO-10303-21;
HEADER;
FILE_DESCRIPTION(('complex flatness tolerance'), '2;1');
FILE_NAME('demo', '2003-12-27T11:57:53', ('SST'), ('SST'), ' ', 'SST', ' ');
FILE_SCHEMA (('AP242_MANAGED_MODEL_BASED_3D_ENGINEERING_MIM_LF { 1 0 10303 442 1 1 4}'));
ENDSEC;
DATA;
#1=SHAPE_ASPECT('','',$,.T.);
#2=(LENGTH_UNIT() NAMED_UNIT(*) SI_UNIT(.MILLI.,.METRE.));
#3=LENGTH_MEASURE_WITH_UNIT(LENGTH_MEASURE(0.005),#2);
#4=(
FLATNESS_TOLERANCE()
GEOMETRIC_TOLERANCE('Flatness.1','',#3,#1)
GEOMETRIC_TOLERANCE_WITH_DEFINED_AREA_UNIT(.RECTANGULAR.,#3)
GEOMETRIC_TOLERANCE_WITH_DEFINED_UNIT(#3)
);
ENDSEC;
END-ISO-10303-21;
`

func TestParseDoesNotWriteRawDebugTurtleFile(t *testing.T) {
	tempDir := t.TempDir()
	debugDir := filepath.Join(tempDir, "step", "p21", "testdata")
	require.NoError(t, os.MkdirAll(debugDir, 0o755))

	previousWorkingDir, err := os.Getwd()
	require.NoError(t, err)
	require.NoError(t, os.Chdir(tempDir))
	t.Cleanup(func() {
		require.NoError(t, os.Chdir(previousWorkingDir))
	})

	graph, err := Import(bufio.NewReader(strings.NewReader(minimalP21)), log.New(io.Discard, "", 0))
	require.NoError(t, err)
	require.NotNil(t, graph)

	rawDebugTurtle := filepath.Join(debugDir, "first.ttl")
	_, err = os.Stat(rawDebugTurtle)
	assert.True(t, os.IsNotExist(err), "Import should not write debug files")
}

func TestParseKeepsComplexFlatnessToleranceDeterministically(t *testing.T) {
	graph, err := Import(bufio.NewReader(strings.NewReader(flatnessToleranceP21)), log.New(io.Discard, "", 0))
	require.NoError(t, err)
	require.Len(t, nodesOfType(t, graph, sso.FlatnessTolerance), 1)
}

func TestParseOmitsConnotationalTypesAndKeepsAttributes(t *testing.T) {
	complex := `#4=(
FLATNESS_TOLERANCE()
GEOMETRIC_TOLERANCE('Flatness.1','',#3,#1)
GEOMETRIC_TOLERANCE_WITH_DEFINED_AREA_UNIT(.RECTANGULAR.,#3)
GEOMETRIC_TOLERANCE_WITH_DEFINED_UNIT(#3)
);`
	for _, tc := range []struct {
		name, record string
		mainClass    sst.Elementer
		area         bool
	}{
		{"simple unit", "#4=GEOMETRIC_TOLERANCE_WITH_DEFINED_UNIT('Flatness.1','',#3,#1,#3);", sso.GeometricTolerance, false},
		{"simple area", "#4=GEOMETRIC_TOLERANCE_WITH_DEFINED_AREA_UNIT('Flatness.1','',#3,#1,#3,.RECTANGULAR.,#3);", sso.GeometricTolerance, true},
		{"complex flatness", complex, sso.FlatnessTolerance, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			source := strings.Replace(flatnessToleranceP21, complex, tc.record, 1)
			graph, err := Import(bufio.NewReader(strings.NewReader(source)), nil)
			require.NoError(t, err)
			t.Cleanup(graph.Stage().Close)
			assert.Empty(t, nodesOfType(t, graph, sso.GeometricToleranceWithDefinedUnit))
			assert.Empty(t, nodesOfType(t, graph, sso.GeometricToleranceWithDefinedUnitAreaUnit))
			nodes := nodesOfType(t, graph, tc.mainClass)
			require.Len(t, nodes, 1)
			tolerance := nodes[0]
			assert.Equal(t, []sst.Term{sst.String("Flatness.1")}, tolerance.GetObjects(rdfs.Label))
			require.Len(t, tolerance.GetObjects(sso.TolerancedShapeAspect), 1)
			quantities := nodesOfType(t, graph, qau.Length)
			require.Len(t, quantities, 1)
			assert.Equal(t, []sst.Term{sst.Double(0.005)}, quantities[0].GetObjects(qau.MilliMetre))
			assert.Equal(t, []sst.Term{quantities[0]}, tolerance.GetObjects(sso.GeometricToleranceWithDefinedUnitSize))
			if tc.area {
				values := tolerance.GetObjects(sso.GeometricToleranceWithDefinedAreaUnitType)
				require.Len(t, values, 1)
				assert.True(t, values[0].(sst.IBNode).Is(sso.AreaUnitType_rectangular))
				assert.Equal(t, []sst.Term{quantities[0]}, tolerance.GetObjects(sso.GeometricToleranceWithDefinedUnitSize2))
			}
		})
	}
}

func TestParseRawAcceptsWrappedHeaderStrings(t *testing.T) {
	graph, _, err := parseRaw(bufio.NewReader(strings.NewReader(multilineHeaderStringP21)), log.New(io.Discard, "", 0))

	require.NoError(t, err)
	require.NotNil(t, graph)
}

func TestParseRawSkipsStrayNULBytes(t *testing.T) {
	corrupted := strings.Replace(minimalP21, "ENDSEC;\nDATA;", "ENDSEC;\n\x00DATA;", 1)
	require.Contains(t, corrupted, "\x00", "the test input should actually contain a NUL byte")

	graph, _, err := parseRaw(bufio.NewReader(strings.NewReader(corrupted)), nil)

	require.NoError(t, err)
	require.NotNil(t, graph)
}

func TestParseRawHandlesUserDefinedKeyword(t *testing.T) {
	withUserDefinedKeyword := strings.Replace(minimalP21, "DATA;\n", "DATA;\n#1=!AUTHORS('Jim','Mike');\n", 1)

	graph, records, err := parseRaw(bufio.NewReader(strings.NewReader(withUserDefinedKeyword)), nil)

	require.NoError(t, err)
	require.NotNil(t, graph)

	var names []string
	for _, entity := range records.entities {
		names = append(names, entity.name)
	}
	assert.Contains(t, names, "!AUTHORS", "the user-defined keyword's entity should keep its \"!\" prefix")
}

func TestParseRawAcceptsLeadingZeroIntegerLiteralsAndInstanceNames(t *testing.T) {
	withLeadingZeros := strings.Replace(minimalP21, "DATA;\n", "DATA;\n#0019=!AUTHORS(019, 00042);\n", 1)

	graph, _, err := parseRaw(bufio.NewReader(strings.NewReader(withLeadingZeros)), nil)

	require.NoError(t, err)
	require.NotNil(t, graph)
}

func TestParseRawSkipsTrailingContentAfterEndISO(t *testing.T) {
	withTrailingHTML := minimalP21 + "</pre></font>\n"

	graph, _, err := parseRaw(bufio.NewReader(strings.NewReader(withTrailingHTML)), nil)

	require.NoError(t, err)
	require.NotNil(t, graph)
}

func TestParseRawStillRecognizesRealSignatureSectionAfterEndISO(t *testing.T) {
	withSignature := minimalP21 + "SIGNATURE\ndvgLYb3tnkuyGfQJoM7N6IIb\n\tENDSEC;\n"

	graph, _, err := parseRaw(bufio.NewReader(strings.NewReader(withSignature)), nil)

	require.NoError(t, err)
	require.NotNil(t, graph)
}

func TestParseRawJoinsRealExponentSplitAcrossRawLineBreak(t *testing.T) {
	withSplitExponent := strings.Replace(minimalP21, "DATA;\n", "DATA;\n#1=!AUTHORS(-1.873709\r\n60270E-14);\n", 1)

	graph, records, err := parseRaw(bufio.NewReader(strings.NewReader(withSplitExponent)), nil)

	require.NoError(t, err)
	require.NotNil(t, graph)
	assert.Contains(t, rawAttributeValues(t, records), sst.Double(-1.87370960270e-14),
		"the digits and the exponent the wrap left on either side belong to one real")
}

func TestParseRawJoinsRealSplitAtItsDecimalPointAcrossRawLineBreak(t *testing.T) {
	withSplitDecimalPoint := strings.Replace(minimalP21, "DATA;\n", "DATA;\n#1=!AUTHORS(90\r\n.0000187240);\n", 1)

	graph, records, err := parseRaw(bufio.NewReader(strings.NewReader(withSplitDecimalPoint)), nil)

	require.NoError(t, err)
	require.NotNil(t, graph)
	assert.Contains(t, rawAttributeValues(t, records), sst.Double(90.0000187240),
		"a wrap before the decimal point must not leave an integer and a real behind")
}

func TestParseRawToleratesControlCharactersInsideStringLiterals(t *testing.T) {
	withControlCharacter := strings.Replace(minimalP21, "DATA;\n", "DATA;\n#1=!AUTHORS('0?\x12?');\n", 1)

	graph, records, err := parseRaw(bufio.NewReader(strings.NewReader(withControlCharacter)), nil)

	require.NoError(t, err)
	require.NotNil(t, graph)
	assert.Contains(t, rawAttributeValues(t, records), sst.String("0?\x12?"))
}

func TestParseRawAcceptsLeadingDotRealLiteral(t *testing.T) {
	withLeadingDotReal := strings.Replace(minimalP21, "DATA;\n", "DATA;\n#1=!AUTHORS(.1,0.);\n", 1)

	graph, _, err := parseRaw(bufio.NewReader(strings.NewReader(withLeadingDotReal)), nil)

	require.NoError(t, err)
	require.NotNil(t, graph)
}

func TestParseRawJoinsRealLiteralSplitAcrossRawLineBreak(t *testing.T) {
	withSplitReal := strings.Replace(minimalP21, "DATA;\n", "DATA;\n#1=!AUTHORS(0.000000\r\n00000);\n", 1)

	graph, _, err := parseRaw(bufio.NewReader(strings.NewReader(withSplitReal)), nil)

	require.NoError(t, err)
	require.NotNil(t, graph)
}

func TestParseRawJoinsIntegerLiteralSplitAcrossRawLineBreak(t *testing.T) {
	withSplitInteger := strings.Replace(minimalP21, "DATA;\n", "DATA;\n#1=!AUTHORS(12\r\n34);\n", 1)

	graph, _, err := parseRaw(bufio.NewReader(strings.NewReader(withSplitInteger)), nil)

	require.NoError(t, err)
	require.NotNil(t, graph)
}

func TestParseRawJoinsKeywordSplitAcrossRawLineBreak(t *testing.T) {
	withSplitKeyword := strings.Replace(minimalP21, "DATA;\n", "DATA;\n#1=(REPRE\r\nSENTATION_ITEM('x'));\n", 1)

	graph, _, err := parseRaw(bufio.NewReader(strings.NewReader(withSplitKeyword)), nil)

	require.NoError(t, err)
	require.NotNil(t, graph)
}

func TestParseRawJoinsInstanceNameSplitAcrossRawLineBreak(t *testing.T) {
	withSplitInstanceName := strings.Replace(minimalP21, "DATA;\n", "DATA;\n#1234\r\n5=!AUTHORS($);\n", 1)

	graph, _, err := parseRaw(bufio.NewReader(strings.NewReader(withSplitInstanceName)), nil)

	require.NoError(t, err)
	require.NotNil(t, graph)
}

func TestParseRawTreatsTabAsToleratedInsideStringLiterals(t *testing.T) {
	withTabInString := strings.Replace(minimalP21, "DATA;\n", "DATA;\n#1=!AUTHORS('a\tb');\n", 1)

	graph, _, err := parseRaw(bufio.NewReader(strings.NewReader(withTabInString)), nil)

	require.NoError(t, err)
	require.NotNil(t, graph)
}

func TestParseRawTreatsUnrecognizedBackslashAsLiteralInStringLiterals(t *testing.T) {
	withUndoubledBackslash := strings.Replace(minimalP21, "DATA;\n", `DATA;`+"\n"+`#1=!AUTHORS('C:\SH_90\shipt');`+"\n", 1)

	graph, _, err := parseRaw(bufio.NewReader(strings.NewReader(withUndoubledBackslash)), nil)

	require.NoError(t, err)
	require.NotNil(t, graph)
}

func TestParseRawAcceptsTrailingCommaInList(t *testing.T) {
	withTrailingCommaInList := strings.Replace(minimalP21, "DATA;\n", "DATA;\n#1=!AUTHORS((1,2,));\n", 1)

	graph, _, err := parseRaw(bufio.NewReader(strings.NewReader(withTrailingCommaInList)), nil)

	require.NoError(t, err)
	require.NotNil(t, graph)
}

func TestParseRawAcceptsTrailingCommaInParameterList(t *testing.T) {
	withTrailingCommaInParameterList := strings.Replace(minimalP21, "DATA;\n", "DATA;\n#1=!AUTHORS(1,2,);\n", 1)

	graph, _, err := parseRaw(bufio.NewReader(strings.NewReader(withTrailingCommaInParameterList)), nil)

	require.NoError(t, err)
	require.NotNil(t, graph)
}

func TestParseRawAcceptsUnterminatedExtendedEscapeAtStringClose(t *testing.T) {
	withUnterminatedEscape := strings.Replace(minimalP21, "DATA;\n", `DATA;`+"\n"+`#1=!AUTHORS('Part21Critical1\X2\FF11FF12');`+"\n", 1)

	graph, _, err := parseRaw(bufio.NewReader(strings.NewReader(withUnterminatedEscape)), nil)

	require.NoError(t, err)
	require.NotNil(t, graph)
}

func TestParseRawAcceptsMissingCommaBetweenUntypedParameters(t *testing.T) {
	withMissingComma := strings.Replace(minimalP21, "DATA;\n", "DATA;\n#1=!AUTHORS('a',.T.'1');\n", 1)

	graph, records, err := parseRaw(bufio.NewReader(strings.NewReader(withMissingComma)), nil)

	require.NoError(t, err)
	require.NotNil(t, graph)
	assert.Contains(t, rawAttributeValues(t, records), sst.String("1"),
		"the parameter run together with the enumeration is still a value of its own")
}

func TestParseRawAcceptsStrayParenthesisBeforeComplexInstanceEnd(t *testing.T) {
	withStrayParenthesis := strings.Replace(minimalP21, "DATA;\n", "DATA;\n#1=(MASS_UNIT()NAMED_UNIT($)));\n", 1)

	graph, records, err := parseRaw(bufio.NewReader(strings.NewReader(withStrayParenthesis)), nil)

	require.NoError(t, err)
	require.NotNil(t, graph)
	assert.Len(t, complexInstanceMembers(t, records), 2)
}

func TestParseRawAcceptsStrayParenthesisBetweenComplexInstanceMembers(t *testing.T) {
	withStrayParenthesis := strings.Replace(minimalP21, "DATA;\n", "DATA;\n#1=(MASS_UNIT())NAMED_UNIT($));\n", 1)

	graph, records, err := parseRaw(bufio.NewReader(strings.NewReader(withStrayParenthesis)), nil)

	require.NoError(t, err)
	require.NotNil(t, graph)
	assert.Len(t, complexInstanceMembers(t, records), 2,
		"the members after the record closed early still belong to the same instance")
}

func TestParseRawAcceptsExtendedEscapeShortOfAWholeRune(t *testing.T) {
	withShortEscape := strings.Replace(minimalP21, "DATA;\n", `DATA;`+"\n"+`#1=!AUTHORS('GEWINDESCHWEI\X2\df\X0\BOLZEN');`+"\n", 1)

	graph, records, err := parseRaw(bufio.NewReader(strings.NewReader(withShortEscape)), nil)

	require.NoError(t, err)
	require.NotNil(t, graph)
	assert.Contains(t, rawAttributeValues(t, records), sst.String("GEWINDESCHWEIßBOLZEN"))
}

func TestParseRawReportsSyntaxErrorsWithoutPanicWhenErrorReporterIsNil(t *testing.T) {
	graph, _, err := parseRaw(bufio.NewReader(strings.NewReader("NOT A VALID STEP FILE;\n")), nil)

	require.ErrorIs(t, err, ErrParsingFailed)
	assert.Contains(t, err.Error(), "1:1 syntax error")
	require.NotNil(t, graph)
}

func TestParseRawReportsSyntaxErrorsToNonNilErrorReporter(t *testing.T) {
	var messages []string
	reporter := errorReporterFunc(func(v ...interface{}) {
		messages = append(messages, fmt.Sprint(v...))
	})

	_, _, err := parseRaw(bufio.NewReader(strings.NewReader("NOT A VALID STEP FILE;\n")), reporter)

	require.ErrorIs(t, err, ErrParsingFailed)
	assert.NotEmpty(t, messages)
}

func TestParseRawReturnsPreConversionRecords(t *testing.T) {
	file, err := os.Open("testdata/as1-ec-214.stp")
	require.NoError(t, err)
	t.Cleanup(func() {
		require.NoError(t, file.Close())
	})

	graph, records, err := parseRaw(bufio.NewReader(file), log.New(io.Discard, "", 0))
	require.NoError(t, err)
	require.NotNil(t, graph)

	assert.NotEmpty(t, rawAttributeValues(t, records), "records should hold the parsed attribute values")
	assert.False(t, graphHasPredicate(t, graph, ssmeta.EntityInstanceType), "parsing should not write parser Triples")
}

func TestParseDoesNotUseRDFListAsPredicate(t *testing.T) {
	graph := parseAS1EC214Fixture(t)

	var subjects []string
	require.NoError(t, graph.ForIRINodes(func(node sst.IBNode) error {
		node.ForAll(func(_ int, s, p sst.IBNode, _ sst.Term) error {
			if node == s && p.Is(rdf.List) {
				subjects = append(subjects, s.PrefixedFragment())
			}
			return nil
		})
		return nil
	}))

	assert.Empty(t, subjects, "rdf:List is a class used for collection ranges, not an attribute predicate")
}

func TestParseMapsRepresentationItemsAndContextFromOntology(t *testing.T) {
	graph := parseAS1EC214Fixture(t)

	for _, typ := range []sst.Elementer{rep.AdvancedBrepShapeRepresentation, rep.ShapeRepresentation} {
		nodes := nodesOfType(t, graph, typ)
		require.NotEmpty(t, nodes)

		for _, node := range nodes {
			items := node.GetObjects(rep.Item)
			require.NotEmpty(t, items, "%s should have rep:item values", node.PrefixedFragment())
			for _, item := range items {
				_, isCollection := item.(sst.IBNode).AsCollection()
				assert.False(t, isCollection, "%s rep:item is a SET and should be repeated triples", node.PrefixedFragment())
			}

			contexts := node.GetObjects(rep.ContextOfItems)
			require.Len(t, contexts, 1, "%s should have one rep:contextOfItems value", node.PrefixedFragment())
			_, isCollection := contexts[0].(sst.IBNode).AsCollection()
			assert.False(t, isCollection, "%s rep:contextOfItems should be a direct representation context", node.PrefixedFragment())
		}
	}
}

func TestParsePreservesCommonDatumLists(t *testing.T) {
	for _, tc := range []struct {
		name, base string
		labels     []string
	}{
		{"two members", "COMMON_DATUM_LIST((#12,#11))", []string{"second", "first"}},
		{"three members", "COMMON_DATUM_LIST((#12,#11,#13))", []string{"second", "first", "third"}},
		{"scalar datum", "#10", nil},
	} {
		t.Run(tc.name, func(t *testing.T) {
			data := strings.Replace(shapeAspectOfProductDefinitionShapeP21, "ENDSEC;\nEND-ISO", fmt.Sprintf(`
#10=DATUM('datum','',#8,.F.,'A');
#11=DATUM_REFERENCE_ELEMENT('first','',#8,.F.,#10,$);
#12=DATUM_REFERENCE_ELEMENT('second','',#8,.F.,#10,$);
#13=DATUM_REFERENCE_ELEMENT('third','',#8,.F.,#10,$);
#14=DATUM_REFERENCE_COMPARTMENT('compartment','',#8,.F.,%s,$);
ENDSEC;
END-ISO`, tc.base), 1)
			graph, err := Import(bufio.NewReader(strings.NewReader(data)), nil)
			require.NoError(t, err)
			t.Cleanup(graph.Stage().Close)
			compartments := nodesOfType(t, graph, sso.DatumReferenceCompartment)
			require.Len(t, compartments, 1)
			values := compartments[0].GetObjects(sso.BaseDatum)
			require.Len(t, values, 1, "baseDatum must remain one SELECT value")
			if tc.labels == nil {
				assert.Equal(t, nodesOfType(t, graph, sso.Datum)[0], values[0])
			} else {
				members := collectionMembers(t, values[0])
				require.Len(t, members, len(tc.labels))
				for i, member := range members {
					node, ok := member.(sst.IBNode)
					require.True(t, ok)
					assert.True(t, node.CheckTriple(rdfs.Label, sst.String(tc.labels[i])))
				}
			}
			report, err := validate.Validate(graph.Stage(), validate.KindFunctionalProperty)
			require.NoError(t, err)
			assert.True(t, report.Passed, report.FormatHumanReadable())
		})
	}
}

func TestParseMapsEdgeLoopEdgeListFromPathOntology(t *testing.T) {
	graph := parseAS1EC214Fixture(t)

	edgeLoops := nodesOfType(t, graph, rep.EdgeLoop)
	require.NotEmpty(t, edgeLoops)

	for _, edgeLoop := range edgeLoops {
		edgeLists := edgeLoop.GetObjects(rep.EdgeList)
		require.Len(t, edgeLists, 1, "%s should have one rep:edgeList value", edgeLoop.PrefixedFragment())
		edgeMembers := collectionMembers(t, edgeLists[0])
		require.NotEmpty(t, edgeMembers, "%s rep:edgeList should preserve the EXPRESS LIST as an RDF collection", edgeLoop.PrefixedFragment())

		orientationLists := edgeLoop.GetObjects(rep.OrientationList)
		require.Len(t, orientationLists, 1, "%s should have one rep:orientationList value paired with rep:edgeList", edgeLoop.PrefixedFragment())
		orientationMembers := collectionMembers(t, orientationLists[0])
		require.Len(t, orientationMembers, len(edgeMembers), "%s should preserve one orientation per edge", edgeLoop.PrefixedFragment())

		for _, member := range edgeMembers {
			edge, ok := member.(sst.IBNode)
			require.True(t, ok, "%s rep:edgeList should contain edge nodes", edgeLoop.PrefixedFragment())
			assert.False(t, hasObject(edge, rdf.Type, rep.OrientedEdge), "%s rep:edgeList should contain edge elements, not oriented-edge wrappers", edgeLoop.PrefixedFragment())
		}
		for _, member := range orientationMembers {
			_, ok := member.(sst.Boolean)
			assert.True(t, ok, "%s rep:orientationList should contain booleans", edgeLoop.PrefixedFragment())
		}
	}
}

func TestParseMapsProductDefinitionFormationWithSpecifiedSourceToCombinedPart(t *testing.T) {
	graph, err := Import(bufio.NewReader(strings.NewReader(productDefinitionFormationWithSpecifiedSourceP21)), log.New(io.Discard, "", 0))
	require.NoError(t, err)

	part := nodeOfTypeWithLiteral(t, graph, sso.Part_PartDesign, sso.ID, sst.String("part-1"))
	require.NotNil(t, part)
	assert.Contains(t, part.GetObjects(sso.VersionID), sst.String("v1"))
	assert.Contains(t, part.GetObjects(sso.ViewID), sst.String("view-1"))
	assert.Empty(t, nodesOfType(t, graph, sso.PartVersion))
	assert.Empty(t, nodesOfType(t, graph, sso.PartDesign))
	assert.False(t, graphHasPredicate(t, graph, sso.HasPartVersion))
	assert.False(t, graphHasPredicate(t, graph, sso.HasProductDefinition))
}

func TestParseAcceptsProductSharedBySeveralProductCategories(t *testing.T) {
	graph, err := Import(bufio.NewReader(strings.NewReader(twoProductCategoriesP21)), log.New(io.Discard, "", 0))
	require.NoError(t, err)

	part := nodeOfTypeWithLiteral(t, graph, sso.Part_PartDesign, sso.ID, sst.String("part-1"))
	require.NotNil(t, part, "one product stays one part however many categories name it")
	assert.Len(t, part.GetObjects(sso.ID), 1)
	assert.Len(t, part.GetObjects(rdfs.Label), 1)
}

func TestParseAcceptsUncertaintyMeasureSharedBySeveralContexts(t *testing.T) {
	graph, err := Import(bufio.NewReader(strings.NewReader(sharedUncertaintyMeasureP21)), log.New(io.Discard, "", 0))
	require.NoError(t, err)

	contexts := nodesOfType(t, graph, rep.GlobalUncertaintyAssignedContext)
	require.Len(t, contexts, 2)

	for _, context := range contexts {
		uncertainties := context.GetObjects(rep.GlobalUncertainty)
		require.Len(t, uncertainties, 1, "%s should link the shared uncertainty measure once", context.PrefixedFragment())
		uncertainty, ok := uncertainties[0].(sst.IBNode)
		require.True(t, ok)
		assert.Equal(t, []sst.Term{sst.String("distance_accuracy_value")}, uncertainty.GetObjects(rdfs.Label))
	}
}

func TestParseAcceptsOccurrenceReferenceDesignatorRepeatingItsID(t *testing.T) {
	graph, err := Import(bufio.NewReader(strings.NewReader(occurrenceWithReferenceDesignatorP21)), log.New(io.Discard, "", 0))
	require.NoError(t, err)

	occurrences := nodesOfType(t, graph, sso.SingleOccurrence)
	require.Len(t, occurrences, 1)
	assert.Equal(t, []sst.Term{sst.String("1")}, occurrences[0].GetObjects(sso.ID))
	reifiers := nodesOfType(t, graph, rdf.Statement)
	require.Len(t, reifiers, 1)
	triple := requireAssertedReifier(t, reifiers[0], sso.NextAssemblyOccurrenceUsage)
	assert.Equal(t, occurrences[0], triple.Object())
}

func TestParseIgnoresDescribingAttributesOnAnOmittedValue(t *testing.T) {
	// NAME_ATTRIBUTE's described item is "$", which resolves to the shared
	// ssmeta:indeterminateValue node: nothing to describe, and not writable.
	withOmittedTarget := strings.Replace(minimalP21, "DATA;\n",
		"DATA;\n#1=NAME_ATTRIBUTE('Chair',$);\n", 1)

	graph, err := Import(bufio.NewReader(strings.NewReader(withOmittedTarget)), log.New(io.Discard, "", 0))

	require.NoError(t, err)
	require.NotNil(t, graph)
}

func TestParseResolvesShapeAspectProductDefinitionShapeWrapper(t *testing.T) {
	graph, err := Import(bufio.NewReader(strings.NewReader(shapeAspectOfProductDefinitionShapeP21)), log.New(io.Discard, "", 0))
	require.NoError(t, err)

	shapeElements := nodesOfType(t, graph, sso.ShapeElement)
	require.Len(t, shapeElements, 1)

	assert.Empty(t, shapeElements[0].GetObjects(lci.ArrangedPartOf), "final RDF should navigate from part design to shape element")

	partDesigns := nodesOfType(t, graph, sso.Part_PartDesign)
	require.Len(t, partDesigns, 1)
	partDesign := partDesigns[0]
	assert.True(t, hasObject(partDesign, rdf.Type, sso.Part_PartDesign))
	assert.Contains(t, partDesign.GetObjects(lci.HasArrangedPart), shapeElements[0])
	assert.Empty(t, nodesOfType(t, graph, lci.PropertyDefinition), "dummy product_definition_shape wrapper should not become a dynamic property")
}

func TestStepEntityOntologyNodeSelectsExpectedOntologyClass(t *testing.T) {
	graph := newTestGraph(t)
	cp := newConversionParameters(graph, newTestRecords(graph))
	cases := []struct {
		stepName    string
		expected    sst.Elementer
		unexpected  sst.Elementer
		description string
	}{
		{"FLATNESS_TOLERANCE", sso.FlatnessTolerance, nil, "non-REP ontology lookup"},
		{"MODEL_GEOMETRIC_VIEW", rep.ModelGeometricView, nil, "duplicate entity map keeps specific main class"},
		{"SURFACE", rep.Surface, rep.ElementarySurface, "superclass wins when subtype adds mapped attributes"},
	}

	for _, tc := range cases {
		t.Run(tc.description, func(t *testing.T) {
			node := cp.stepEntityOntologyNode(tc.stepName)

			require.NotNil(t, node)
			assert.True(t, node.Is(tc.expected))
			if tc.unexpected != nil {
				assert.False(t, node.Is(tc.unexpected))
			}
		})
	}
}

func TestStepEntityOntologyNodeDoesNotMapUnsupportedAdministrativeEntities(t *testing.T) {
	graph := newTestGraph(t)
	cp := newConversionParameters(graph, newTestRecords(graph))

	for _, name := range []string{
		"CC_DESIGN_APPROVAL",
		"APPROVAL_PERSON_ORGANIZATION",
		"APPROVAL_ROLE",
		"APPROVAL_DATE_TIME",
		"APPROVAL",
		"APPROVAL_STATUS",
		"CC_DESIGN_SECURITY_CLASSIFICATION",
		"SECURITY_CLASSIFICATION",
		"SECURITY_CLASSIFICATION_LEVEL",
		"CC_DESIGN_DATE_AND_TIME_ASSIGNMENT",
		"DATE_TIME_ROLE",
		"DATE_AND_TIME",
		"LOCAL_TIME",
		"COORDINATED_UNIVERSAL_TIME_OFFSET",
		"CALENDAR_DATE",
		"CC_DESIGN_PERSON_AND_ORGANIZATION_ASSIGNMENT",
		"PERSON_AND_ORGANIZATION_ROLE",
		"PERSON_AND_ORGANIZATION",
		"ORGANIZATION",
		"PERSON",
	} {
		assert.Nil(t, cp.stepEntityOntologyNode(name), name)
	}
}

func TestOntologyEntityCachesKindAndAttributeOrder(t *testing.T) {
	graph := newTestGraph(t)
	cp := newConversionParameters(graph, newTestRecords(graph))

	entity := cp.ontologyEntity("ADVANCED_FACE")

	require.NotNil(t, entity.ontologyObject)
	assert.True(t, entity.ontologyObject.Is(rep.AdvancedFace))
	assert.Equal(t, ontologyMainClass, entity.ontologyType)
	assert.NotEmpty(t, entity.attributeOrders)

	cached := cp.ontologyEntity("advanced_face")
	assert.Equal(t, entity.ontologyObject, cached.ontologyObject)
	assert.Len(t, cp.ontologyEntityCache, 1)
}

func TestExtractNodeUsesStepImMapSupertypeOrder(t *testing.T) {
	graph := newTestGraph(t)
	cp := newConversionParameters(graph, newTestRecords(graph))
	subject := graph.CreateIRINode("subject")
	firstSuper := graph.CreateIRINode("first-super")
	secondSuper := graph.CreateIRINode("second-super")
	firstAttribute := graph.CreateIRINode("first-attribute")
	secondAttribute := graph.CreateIRINode("second-attribute")

	subject.AddStatement(rdf.Type, ssmeta.MainClass)
	subject.AddStatement(rdfs.SubClassOf, secondSuper)
	subject.AddStatement(rdfs.SubClassOf, firstSuper)
	subject.AddStatement(ssmeta.StepImMapSupertypeOrder, graph.CreateCollection(firstSuper, secondSuper))
	firstSuper.AddStatement(ssmeta.StepImMapAttributeOrder, graph.CreateCollection(firstAttribute))
	secondSuper.AddStatement(ssmeta.StepImMapAttributeOrder, graph.CreateCollection(secondAttribute))

	var entity entityMapping
	cp.extractNode(subject, &entity, "")

	var actual []string
	for _, attribute := range entity.attributeOrders {
		actual = append(actual, attribute.Fragment())
	}
	assert.Equal(t, []string{firstAttribute.Fragment(), secondAttribute.Fragment()}, actual)
}

// Part 21 lists the attributes of every distinct supertype, even when two of
// them map to the same ontology property, as characterized_object.name and
// shape_aspect.name both map to rdfs:label in default_model_geometric_view. A
// supertype reached twice through a diamond still contributes its attributes once.
func TestExtractNodeKeepsOnePositionPerSupertypeAttribute(t *testing.T) {
	graph := newTestGraph(t)
	cp := newConversionParameters(graph, newTestRecords(graph))
	subject := graph.CreateIRINode("subject")
	firstSuper := graph.CreateIRINode("first-super")
	secondSuper := graph.CreateIRINode("second-super")
	sharedRoot := graph.CreateIRINode("shared-root")
	label := graph.CreateIRINode("label")
	rootAttribute := graph.CreateIRINode("root-attribute")
	firstAttribute := graph.CreateIRINode("first-attribute")
	secondAttribute := graph.CreateIRINode("second-attribute")

	subject.AddStatement(rdf.Type, ssmeta.MainClass)
	subject.AddStatement(ssmeta.StepImMapSupertypeOrder, graph.CreateCollection(firstSuper, secondSuper))
	for _, super := range []sst.IBNode{firstSuper, secondSuper} {
		super.AddStatement(rdfs.SubClassOf, sharedRoot)
	}
	sharedRoot.AddStatement(ssmeta.StepImMapAttributeOrder, graph.CreateCollection(rootAttribute))
	firstSuper.AddStatement(ssmeta.StepImMapAttributeOrder, graph.CreateCollection(label, firstAttribute))
	secondSuper.AddStatement(ssmeta.StepImMapAttributeOrder, graph.CreateCollection(label, secondAttribute))

	var entity entityMapping
	cp.extractNode(subject, &entity, "")

	var actual []string
	for _, attribute := range entity.attributeOrders {
		actual = append(actual, attribute.Fragment())
	}
	assert.Equal(t, []string{"root-attribute", "label", "first-attribute", "label", "second-attribute"}, actual)
}

// A subtype that redeclares an inherited attribute, as
// mechanical_design_and_draughting_relationship redeclares rep_1 and rep_2 of
// representation_relationship, lists it again in its own attribute order, but
// Part 21 gives a redeclared attribute no new position.
func TestExtractNodeIgnoresRedeclaredAttributes(t *testing.T) {
	graph := newTestGraph(t)
	cp := newConversionParameters(graph, newTestRecords(graph))
	subject := graph.CreateIRINode("subject")
	super := graph.CreateIRINode("super")
	domain := graph.CreateIRINode("domain")
	rangeAttribute := graph.CreateIRINode("range")

	subject.AddStatement(rdf.Type, ssmeta.MainClass)
	subject.AddStatement(rdfs.SubClassOf, super)
	super.AddStatement(ssmeta.StepImMapAttributeOrder, graph.CreateCollection(domain, rangeAttribute))
	subject.AddStatement(ssmeta.StepImMapAttributeOrder, graph.CreateCollection(domain, rangeAttribute))

	var entity entityMapping
	cp.extractNode(subject, &entity, "")

	var actual []string
	for _, attribute := range entity.attributeOrders {
		actual = append(actual, attribute.Fragment())
	}
	assert.Equal(t, []string{"domain", "range"}, actual)
}

func TestEnumerationElementUsesOntologyEnumerationMaps(t *testing.T) {
	graph := newTestGraph(t)
	cp := newConversionParameters(graph, newTestRecords(graph))
	cases := []struct {
		attribute sst.Elementer
		enumName  string
		expected  sst.Element
	}{
		{rep.KnotSpec, "PIECEWISE_BEZIER_KNOTS", rep.KnotType_PiecewiseBezierKnots.Element},
		{rep.SurfaceStyleUsage_side, "BOTH", rep.SurfaceSide_both.Element},
		{rep.PointStyle_marker, "PLUS", rep.MarkerType_plus.Element},
	}

	for _, tc := range cases {
		element, ok := cp.enumerationElement(vocabularyNode(t, graph, tc.attribute), tc.enumName)

		require.True(t, ok)
		assert.Equal(t, tc.expected, element)
	}
}

func TestEnumerationElementRejectsUnmatchedAndAmbiguousTokens(t *testing.T) {
	graph := newTestGraph(t)
	cp := newConversionParameters(graph, newTestRecords(graph))
	for _, tc := range []struct {
		attribute sst.Elementer
		token     string
	}{
		{rep.PointStyle_marker, "UNKNOWN"},
		{rep.KnotSpec, "PLUS"},
		{rdfs.SeeAlso, "SQUARE"}, // Both MarkerType and EndStyleClass admit SQUARE.
	} {
		element, ok := cp.enumerationElement(vocabularyNode(t, graph, tc.attribute), tc.token)
		assert.False(t, ok, "%s", tc.token)
		assert.Equal(t, sst.Element{}, element)
	}
	require.GreaterOrEqual(t, len(enumerationElementIndex()[normalizeStepName("SQUARE")]), 2)
}

func TestParseReifiesAssemblyRelationships(t *testing.T) {
	graph := parseAS1EC214Fixture(t)
	t.Cleanup(graph.Stage().Close)
	assertAssemblyReifierChains(t, graph.Stage(), 13)
	assertNoAssemblyPunning(t, graph)

	report, err := validate.Validate(graph.Stage(), validate.KindRdfType, validate.KindDomainRange)
	require.NoError(t, err)
	for _, findings := range report.Findings {
		for _, finding := range findings {
			if strings.Contains(finding.P, "contextDependentShapeRepresentation") || strings.Contains(finding.P, "transformationOperator") {
				assert.NotEqual(t, "error", finding.Level, "%+v", finding)
			}
		}
	}
}

func TestParseAssemblyReifiersSurviveTurtleAndExtraction(t *testing.T) {
	graph := parseAS1EC214Fixture(t)
	t.Cleanup(graph.Stage().Close)
	var turtle bytes.Buffer
	require.NoError(t, graph.RdfWrite(&turtle, sst.RdfFormatTurtle))
	stage, err := sst.RdfRead(bufio.NewReader(&turtle), sst.RdfFormatTurtle, sst.StrictHandler, sst.DefaultTriplexMode)
	require.NoError(t, err)
	t.Cleanup(stage.Close)
	assertAssemblyReifierChains(t, stage, 13)
	root := stage.NamedGraphs()[0]
	groups, err := filterextraction.SearchRootNodes(root)
	require.NoError(t, err)
	usages, err := filterextraction.CollectNodeAsPredicateUsages(root)
	require.NoError(t, err)
	require.NoError(t, filterextraction.ExtractImportedGraphs(root, groups, usages))
	assertAssemblyReifierChains(t, stage, 13)
}

func assertAssemblyReifierChains(t *testing.T, stage sst.Stage, expected int) {
	t.Helper()
	var chains int
	for _, graph := range stage.NamedGraphs() {
		require.NoError(t, graph.ForIRINodes(func(node sst.IBNode) error {
			for _, object := range node.GetObjects(sso.ContextDependentShapeRepresentation) {
				assembly := requireAssertedReifier(t, node, sso.NextAssemblyOccurrenceUsage)
				assert.True(t, nodeHasType(assembly.Subject().(sst.IBNode), sso.Part_AssemblyDesign))
				assert.True(t, nodeHasType(assembly.Object().(sst.IBNode), sso.SingleOccurrence))
				shape := object.(sst.IBNode)
				requireAssertedReifier(t, shape, rep.ShapeRepresentationRelationshipWithPlacementTransformation)
				operators := shape.GetObjects(rep.TransformationOperator)
				require.Len(t, operators, 1)
				operator := operators[0].(sst.IBNode)
				requireAssertedReifier(t, operator, rep.ItemDefinedTransformation)
				chains++
			}
			return nil
		}))
	}
	assert.Equal(t, expected, chains)
}

func requireAssertedReifier(t *testing.T, node sst.IBNode, predicate sst.ElementInformer) sst.TripleTerm {
	t.Helper()
	types := node.GetObjects(rdf.Type)
	require.Len(t, types, 1, "%s must only be typed rdf:Statement", node.PrefixedFragment())
	assert.True(t, types[0].(sst.IBNode).Is(rdf.Statement))
	require.True(t, node.IsReifier(), "%s", node.PrefixedFragment())
	triples := node.ReifiedTriples()
	require.Len(t, triples, 1)
	triple := triples[0]
	assert.True(t, triple.Predicate().(sst.IBNode).Is(predicate))
	assert.True(t, triple.Subject().(sst.IBNode).CheckTriple(triple.Predicate(), triple.Object()))
	assert.Contains(t, node.OwningGraph().Stage().FindReifiers(triple.Subject(), triple.Predicate(), triple.Object()), node)
	assert.False(t, hasObject(node, rdf.Type, owl.ObjectProperty))
	assert.Empty(t, node.GetObjects(rdfs.SubPropertyOf))
	return triple
}

func assertNoAssemblyPunning(t *testing.T, graph sst.NamedGraph) {
	t.Helper()
	require.NoError(t, graph.ForIRINodes(func(node sst.IBNode) error {
		for _, object := range node.GetObjects(rdfs.SubPropertyOf) {
			base, ok := object.(sst.IBNode)
			if ok {
				assert.False(t, base.Is(sso.NextAssemblyOccurrenceUsage) ||
					base.Is(rep.ShapeRepresentationRelationshipWithPlacementTransformation) ||
					base.Is(rep.ItemDefinedTransformation), "%s retains assembly punning", node.PrefixedFragment())
			}
		}
		return node.ForAll(func(_ int, subject, predicate sst.IBNode, _ sst.Term) error {
			if subject == node {
				assert.False(t, predicate.IsReifier(), "a reifier must not be used as a predicate")
			}
			return nil
		})
	}))
}

const reifiedAssemblyData = `
#1=APPLICATION_CONTEXT('mechanical design');
#2=PRODUCT_CONTEXT('',#1,'mechanical');
#3=PRODUCT_DEFINITION_CONTEXT('part definition',#1,'design');
#4=(GEOMETRIC_REPRESENTATION_CONTEXT(3) REPRESENTATION_CONTEXT('',''));
#10=PRODUCT('parent','Parent','',(#2));
#11=PRODUCT_DEFINITION_FORMATION('v1','',#10);
#12=PRODUCT_DEFINITION('design','',#11,#3);
#13=PRODUCT('child','Child','',(#2));
#14=PRODUCT_DEFINITION_FORMATION('v1','',#13);
#15=PRODUCT_DEFINITION('design','',#14,#3);
#16=PRODUCT_RELATED_PRODUCT_CATEGORY('part','',(#10,#13));
#20=NEXT_ASSEMBLY_USAGE_OCCURRENCE('1','first occurrence','first use',#12,#15,$);
#21=NEXT_ASSEMBLY_USAGE_OCCURRENCE('2','second occurrence','second use',#12,#15,$);
#30=PRODUCT_DEFINITION_SHAPE('','',#12);
#31=PRODUCT_DEFINITION_SHAPE('','',#15);
#32=PRODUCT_DEFINITION_SHAPE('','',#20);
#33=PRODUCT_DEFINITION_SHAPE('','',#21);
#40=CARTESIAN_POINT('origin',(0.,0.,0.));
#41=CARTESIAN_POINT('offset',(10.,0.,0.));
#42=AXIS2_PLACEMENT_3D('child placement',#40,$,$);
#43=AXIS2_PLACEMENT_3D('parent placement',#41,$,$);
#49=ITEM_DEFINED_TRANSFORMATION('placement transform','transform description',#42,#43);
#50=ITEM_DEFINED_TRANSFORMATION('placement transform','transform description',#42,#43);
#51=ID_ATTRIBUTE('transform-id',#49);
#60=SHAPE_REPRESENTATION('Parent shape',(#43),#4);
#61=SHAPE_REPRESENTATION('Child shape',(#42),#4);
#62=SHAPE_DEFINITION_REPRESENTATION(#30,#60);
#63=SHAPE_DEFINITION_REPRESENTATION(#31,#61);
#70=(REPRESENTATION_RELATIONSHIP('first shape link','shape description',#61,#60) REPRESENTATION_RELATIONSHIP_WITH_TRANSFORMATION(#49) SHAPE_REPRESENTATION_RELATIONSHIP());
#71=(REPRESENTATION_RELATIONSHIP('second shape link','shape description',#61,#60) REPRESENTATION_RELATIONSHIP_WITH_TRANSFORMATION(#50) SHAPE_REPRESENTATION_RELATIONSHIP());
#80=CONTEXT_DEPENDENT_SHAPE_REPRESENTATION(#70,#32);
#81=CONTEXT_DEPENDENT_SHAPE_REPRESENTATION(#71,#33);
`

func TestParseReifierIdentityAndMetadata(t *testing.T) {
	for _, shared := range []bool{false, true} {
		t.Run(fmt.Sprintf("shared transformation=%t", shared), func(t *testing.T) {
			data := reifiedAssemblyData
			if shared {
				data = strings.ReplaceAll(data, "WITH_TRANSFORMATION(#50)", "WITH_TRANSFORMATION(#49)")
				data = strings.ReplaceAll(data, "#50=ITEM_DEFINED_TRANSFORMATION('placement transform','transform description',#42,#43);", "")
			}
			graph, err := Import(bufio.NewReader(strings.NewReader(strings.Replace(minimalP21, "DATA;", "DATA;"+data, 1))), log.New(io.Discard, "", 0))
			require.NoError(t, err)
			t.Cleanup(graph.Stage().Close)
			var shapes, operators []sst.IBNode
			require.NoError(t, graph.ForIRINodes(func(node sst.IBNode) error {
				for _, object := range node.GetObjects(sso.ContextDependentShapeRepresentation) {
					assembly := requireAssertedReifier(t, node, sso.NextAssemblyOccurrenceUsage)
					assert.True(t, nodeHasType(assembly.Subject().(sst.IBNode), sso.Part_AssemblyDesign))
					occurrence := assembly.Object().(sst.IBNode)
					assert.Len(t, occurrence.GetObjects(lci.IsDefinedBy), 1)
					assert.Len(t, occurrence.GetObjects(sso.ID), 1)
					shape := object.(sst.IBNode)
					shapeTriple := requireAssertedReifier(t, shape, rep.ShapeRepresentationRelationshipWithPlacementTransformation)
					assert.True(t, shapeTriple.Subject().(sst.IBNode).CheckTriple(rdfs.Label, sst.String("Parent shape")))
					assert.True(t, shapeTriple.Object().(sst.IBNode).CheckTriple(rdfs.Label, sst.String("Child shape")))
					assert.True(t, shape.CheckTriple(rdfs.Comment, sst.String("shape description")))
					values := shape.GetObjects(rep.TransformationOperator)
					require.Len(t, values, 1)
					operator := values[0].(sst.IBNode)
					placement := requireAssertedReifier(t, operator, rep.ItemDefinedTransformation)
					assert.True(t, placement.Subject().(sst.IBNode).CheckTriple(rdfs.Label, sst.String("parent placement")))
					assert.True(t, placement.Object().(sst.IBNode).CheckTriple(rdfs.Label, sst.String("child placement")))
					assert.True(t, operator.CheckTriple(rdfs.Comment, sst.String("transform description")))
					shapes = append(shapes, shape)
					operators = append(operators, operator)
				}
				return nil
			}))
			require.Len(t, shapes, 2)
			assert.NotEqual(t, shapes[0], shapes[1], "distinct STEP relationships retain their identity")
			assert.Equal(t, shared, operators[0] == operators[1])
			assert.True(t, operators[0].CheckTriple(sso.ID, sst.String("transform-id")) || operators[1].CheckTriple(sso.ID, sst.String("transform-id")))
			assertNoAssemblyPunning(t, graph)
		})
	}
}

func TestReplaceReifiedAssemblyNodesPreservesReferences(t *testing.T) {
	graph := newTestGraph(t)
	cp := newConversionParameters(graph, newTestRecords(graph))
	subject := graph.CreateIRINode("parent", rdf.Type, rep.Axis2Placement3D)
	object := graph.CreateIRINode("child", rdf.Type, rep.Axis2Placement3D)
	source := graph.CreateIRINode("source", rdf.Type, ssmeta.EntityInstance)
	source.AddStatement(rdfs.Label, sst.String("placement"))
	owner := graph.CreateIRINode("owner", rdf.Type, rdf.Statement)
	owner.AddStatement(rep.TransformationOperator, source)
	collection := graph.CreateCollection(source, object)
	owner.AddStatement(rep.Item, collection)
	reifier := cp.reifyAssemblyRelationship(source, subject, rep.ItemDefinedTransformation, object)
	require.Same(t, reifier, cp.reifyAssemblyRelationship(source, subject, rep.ItemDefinedTransformation, object))
	cp.replaceReifiedAssemblyNodes()

	assert.Nil(t, graph.GetIRINodeByFragment("source"))
	assert.True(t, owner.CheckTriple(rep.TransformationOperator, reifier))
	assert.Equal(t, []sst.Term{reifier, object}, collection.Members())
	assert.True(t, reifier.CheckTriple(rdfs.Label, sst.String("placement")))
	requireAssertedReifier(t, reifier, rep.ItemDefinedTransformation)
	assertNoAssemblyPunning(t, graph)
}

func TestParseOmitsRemovedDefinitionRepresentationPredicates(t *testing.T) {
	graph := parseAS1EC214Fixture(t)

	var invalidPredicates []string
	var removedPredicates []string
	var propertyDefinitionUses int

	require.NoError(t, graph.ForIRINodes(func(node sst.IBNode) error {
		node.ForAll(func(_ int, s, p sst.IBNode, _ sst.Term) error {
			if node == s && p.Is(rep.Representation) {
				invalidPredicates = append(invalidPredicates, s.PrefixedFragment())
			}
			if node == s && nodeHasType(p, lci.PropertyDefinition) {
				propertyDefinitionUses++
			}
			switch p.PrefixedFragment() {
			case "sso:propertyDefinitionRepresentation", "sso:shapeDefinitionRepresentation":
				removedPredicates = append(removedPredicates, p.PrefixedFragment())
			}
			return nil
		})

		return nil
	}))

	assert.Empty(t, invalidPredicates, "rep:Representation is a class and must not be used as a predicate")
	assert.Empty(t, removedPredicates)
	assert.Equal(t, 45, propertyDefinitionUses)
}

func TestParseMapsShapeDefinitionRepresentationToDefiningGeometry(t *testing.T) {
	graph := parseAS1EC214Fixture(t)

	var definingGeometryCount int
	require.NoError(t, graph.ForIRINodes(func(node sst.IBNode) error {
		if nodeHasType(node, sso.Part_PartDesign) || nodeHasType(node, sso.Part_AssemblyDesign) {
			definingGeometryCount += len(node.GetObjects(sso.DefiningGeometry))
		}
		return nil
	}))

	assert.Greater(t, definingGeometryCount, 0)
}

func TestMapShapeDefinitionRepresentationToTopology(t *testing.T) {
	graph := newTestGraph(t)
	cp := newConversionParameters(graph, newTestRecords(graph))
	partDesign := graph.CreateIRINode("product-definition", sso.PartDesign)
	productDefinitionShape := graph.CreateIRINode("product-definition-shape")
	shapeDefinitionRepresentation := graph.CreateIRINode("shape-definition-representation")
	topology := graph.CreateIRINode(
		"topology",
		rep.EdgeBasedTopologicalRepresentationWithLengthConstraint,
	)

	cp.records.set(shapeDefinitionRepresentation, rawInstance{
		name: SHAPE_DEFINITION_REPRESENTATION,
		MixedValues: []interface{}{
			productDefinitionShape,
			topology,
		},
	})
	cp.rawReferenceIndex = map[sst.IBNode][]sst.IBNode{
		productDefinitionShape: {shapeDefinitionRepresentation},
	}

	cp.addSemanticRepresentationFromProductDefinitionShape(partDesign, productDefinitionShape)

	assert.True(t, partDesign.CheckTriple(sso.Topology, topology))
	assert.False(t, partDesign.CheckTriple(sso.DefiningGeometry, topology))
}

func TestMapPropertyDefinitionRepresentationsConnectsPartDesign(t *testing.T) {
	graph := newTestGraph(t)
	cp := newConversionParameters(graph, newTestRecords(graph))
	propertyDefinitionRepresentation := graph.CreateIRINode("property-definition-representation")
	propertyDefinition := graph.CreateIRINode("property-definition")
	partDesign := graph.CreateIRINode("product-definition", sso.PartDesign)
	representation := graph.CreateIRINode("representation", rep.Representation)
	context := graph.CreateIRINode("representation-context", rep.RepresentationContext)
	realItem := graph.CreateIRINode("saved-view-scale", rep.RealRepresentationItem)
	geometricItem := graph.CreateIRINode("point", rep.CartesianPoint)
	items := newRawList(realItem, geometricItem)
	realItem.AddStatement(rep.DoubleValue, sst.Double(1.1476321174))
	representation.AddStatement(rep.ContextOfItems, context)
	representation.AddStatement(rep.Item, realItem)
	representation.AddStatement(rep.Item, geometricItem)

	cp.records.set(propertyDefinitionRepresentation, rawInstance{
		name:        PROPERTY_DEFINITION_REPRESENTATION,
		MixedValues: []interface{}{propertyDefinition, representation},
	})
	cp.records.set(propertyDefinition, rawInstance{
		name: PROPERTY_DEFINITION,
		MixedValues: []interface{}{
			sst.String("validation property"),
			sst.String(""),
			partDesign,
		},
	})
	cp.records.set(partDesign, rawInstance{name: PRODUCT_DEFINITION})
	cp.records.set(representation, rawInstance{
		name:        REPRESENTATION,
		MixedValues: []interface{}{sst.String(""), items, context},
	})
	cp.records.set(realItem, rawInstance{
		name:        REAL_REPRESENTATION_ITEM,
		MixedValues: []interface{}{sst.String("saved view scale"), sst.Double(1.1476321174)},
	})
	cp.records.set(geometricItem, rawInstance{name: "CARTESIAN_POINT"})

	cp.mapPropertyDefinitionRepresentations()

	assert.True(t, partDesign.CheckTriple(propertyDefinition, representation))
	assert.True(t, hasObject(propertyDefinition, rdf.Type, lci.PropertyDefinition))
	assert.True(t, cp.consumedIRNodes[propertyDefinitionRepresentation])
	assert.False(t, cp.consumedIRNodes[representation])
	assert.Contains(t, realItem.GetObjects(rep.DoubleValue), sst.Double(1.1476321174))
}

func TestMapPropertyDefinitionRepresentationsCollapsesSingleQuantityRepresentation(t *testing.T) {
	graph := newTestGraph(t)
	cp := newConversionParameters(graph, newTestRecords(graph))
	relationship := graph.CreateIRINode("property-definition-representation")
	property := graph.CreateIRINode("property-definition")
	idAttribute := graph.CreateIRINode("id-attribute")
	partDesign := graph.CreateIRINode("product-definition", sso.PartDesign)
	representation := graph.CreateIRINode("representation", rep.Representation)
	context := graph.CreateIRINode("representation-context", rep.RepresentationContext)
	quantity := graph.CreateIRINode("quantity", qau.Length, rep.MeasureRepresentationItem)
	items := newRawList(quantity)
	quantity.AddStatement(qau.Inch, sst.Double(0.024))
	representation.AddStatement(rep.ContextOfItems, context)
	representation.AddStatement(rep.Item, quantity)

	cp.records.set(relationship, rawInstance{
		name:        PROPERTY_DEFINITION_REPRESENTATION,
		MixedValues: []interface{}{property, representation},
	})
	cp.records.set(property, rawInstance{
		name: PROPERTY_DEFINITION,
		MixedValues: []interface{}{
			sst.String("p2313"),
			sst.String("user defined attribute"),
			partDesign,
		},
	})
	cp.records.set(partDesign, rawInstance{name: PRODUCT_DEFINITION})
	cp.records.set(idAttribute, rawInstance{
		name:        ID_ATTRIBUTE,
		MixedValues: []interface{}{sst.String("general property"), property},
	})
	cp.records.set(representation, rawInstance{
		name:        REPRESENTATION,
		MixedValues: []interface{}{sst.String(""), items, context},
	})
	cp.records.set(quantity, rawInstance{name: MEASURE_REPRESENTATION_ITEM})

	cp.applyBasicAttributes()
	cp.mapPropertyDefinitionRepresentations()

	assert.True(t, partDesign.CheckTriple(property, quantity))
	assert.False(t, partDesign.CheckTriple(property, representation))
	assert.True(t, cp.consumedIRNodes[relationship])
	assert.True(t, cp.consumedIRNodes[representation])
	assert.True(t, hasObject(quantity, rdf.Type, qau.Length))
	assert.False(t, hasObject(quantity, rdf.Type, rep.MeasureRepresentationItem))
	assert.Contains(t, quantity.GetObjects(qau.Inch), sst.Double(0.024))
	assert.Contains(t, property.GetObjects(sso.ID), sst.String("general property"))
	assert.Contains(t, property.GetObjects(rdfs.Label), sst.String("p2313"))
	assert.Contains(t, property.GetObjects(rdfs.Comment), sst.String("user defined attribute"))

	cp.removeConsumedIRNodes()
	assert.Zero(t, representation.TripleCount())
	assert.NotZero(t, quantity.TripleCount())
}

func TestMapPropertyDefinitionRepresentationsUsesGeneralPropertyMetadata(t *testing.T) {
	graph := newTestGraph(t)
	cp := newConversionParameters(graph, newTestRecords(graph))
	relationship := graph.CreateIRINode("property-definition-representation")
	property := graph.CreateIRINode("property-definition")
	generalProperty := graph.CreateIRINode("general-property")
	association := graph.CreateIRINode("general-property-association")
	idAttribute := graph.CreateIRINode("id-attribute")
	partDesign := graph.CreateIRINode("product-definition", sso.PartDesign)
	representation := graph.CreateIRINode("representation", rep.Representation)
	quantity := graph.CreateIRINode("quantity", qau.Length, rep.MeasureRepresentationItem)
	representation.AddStatement(rep.Item, quantity)

	cp.records.set(relationship, rawInstance{
		name:        PROPERTY_DEFINITION_REPRESENTATION,
		MixedValues: []interface{}{property, representation},
	})
	cp.records.set(property, rawInstance{
		name: PROPERTY_DEFINITION,
		MixedValues: []interface{}{
			sst.String("property-definition label"),
			sst.String("property-definition comment"),
			partDesign,
		},
	})
	cp.records.set(generalProperty, rawInstance{
		name: GENERAL_PROPERTY,
		MixedValues: []interface{}{
			sst.String("general-property id"),
			sst.String("general-property label"),
			sst.String("general-property comment"),
		},
	})
	cp.records.set(association, rawInstance{
		name:        GENERAL_PROPERTY_ASSOCIATION,
		MixedValues: []interface{}{sst.String(""), nil, generalProperty, property},
	})
	cp.records.set(idAttribute, rawInstance{
		name:        ID_ATTRIBUTE,
		MixedValues: []interface{}{sst.String("property-definition id"), property},
	})
	cp.records.set(partDesign, rawInstance{name: PRODUCT_DEFINITION})
	cp.records.set(representation, rawInstance{
		name:        REPRESENTATION,
		MixedValues: []interface{}{sst.String(""), newRawList(quantity)},
	})
	cp.records.set(quantity, rawInstance{name: MEASURE_REPRESENTATION_ITEM})

	cp.applyBasicAttributes()
	cp.mapPropertyDefinitionRepresentations()

	assert.Equal(t, []sst.Term{sst.String("general-property id")}, property.GetObjects(sso.ID))
	assert.Equal(t, []sst.Term{sst.String("general-property label")}, property.GetObjects(rdfs.Label))
	assert.Equal(t, []sst.Term{sst.String("general-property comment")}, property.GetObjects(rdfs.Comment))
}

func TestMapPropertyDefinitionRepresentationsDoesNotFallBackFromGeneralProperty(t *testing.T) {
	graph := newTestGraph(t)
	cp := newConversionParameters(graph, newTestRecords(graph))
	relationship := graph.CreateIRINode("property-definition-representation")
	property := graph.CreateIRINode("property-definition")
	generalProperty := graph.CreateIRINode("general-property")
	association := graph.CreateIRINode("general-property-association")
	idAttribute := graph.CreateIRINode("id-attribute")
	partDesign := graph.CreateIRINode("product-definition", sso.PartDesign)
	representation := graph.CreateIRINode("representation", rep.Representation)
	quantity := graph.CreateIRINode("quantity", qau.Length, rep.MeasureRepresentationItem)
	representation.AddStatement(rep.Item, quantity)

	cp.records.set(relationship, rawInstance{
		name:        PROPERTY_DEFINITION_REPRESENTATION,
		MixedValues: []interface{}{property, representation},
	})
	cp.records.set(property, rawInstance{
		name: PROPERTY_DEFINITION,
		MixedValues: []interface{}{
			sst.String("property-definition label"),
			sst.String("property-definition comment"),
			partDesign,
		},
	})
	cp.records.set(generalProperty, rawInstance{
		name:        GENERAL_PROPERTY,
		MixedValues: []interface{}{sst.String(""), sst.String("general-property label"), nil},
	})
	cp.records.set(association, rawInstance{
		name:        GENERAL_PROPERTY_ASSOCIATION,
		MixedValues: []interface{}{sst.String(""), nil, generalProperty, property},
	})
	cp.records.set(idAttribute, rawInstance{
		name:        ID_ATTRIBUTE,
		MixedValues: []interface{}{sst.String("property-definition id"), property},
	})
	cp.records.set(partDesign, rawInstance{name: PRODUCT_DEFINITION})
	cp.records.set(representation, rawInstance{
		name:        REPRESENTATION,
		MixedValues: []interface{}{sst.String(""), newRawList(quantity)},
	})
	cp.records.set(quantity, rawInstance{name: MEASURE_REPRESENTATION_ITEM})

	cp.applyBasicAttributes()
	cp.mapPropertyDefinitionRepresentations()

	assert.Empty(t, property.GetObjects(sso.ID))
	assert.Equal(t, []sst.Term{sst.String("general-property label")}, property.GetObjects(rdfs.Label))
	assert.Empty(t, property.GetObjects(rdfs.Comment))
}

func TestMapPropertyDefinitionRepresentationsCollapsesSingleRealValue(t *testing.T) {
	graph := newTestGraph(t)
	cp := newConversionParameters(graph, newTestRecords(graph))
	relationship := graph.CreateIRINode("property-definition-representation")
	property := graph.CreateIRINode("property-definition", lci.PropertyDefinition)
	partDesign := graph.CreateIRINode("product-definition", sso.PartDesign)
	representation := graph.CreateIRINode("representation", rep.Representation)
	context := graph.CreateIRINode("representation-context", rep.RepresentationContext)
	realItem := graph.CreateIRINode("saved-view-scale", rep.RealRepresentationItem)
	items := newRawList(realItem)
	realItem.AddStatement(rep.DoubleValue, sst.Double(45.0))
	representation.AddStatement(rep.ContextOfItems, context)
	representation.AddStatement(rep.Item, realItem)

	cp.records.set(relationship, rawInstance{
		name:        PROPERTY_DEFINITION_REPRESENTATION,
		MixedValues: []interface{}{property, representation},
	})
	cp.records.set(property, rawInstance{
		name:        PROPERTY_DEFINITION,
		MixedValues: []interface{}{sst.String("p1776"), sst.String("user defined attribute"), partDesign},
	})
	cp.records.set(partDesign, rawInstance{name: PRODUCT_DEFINITION})
	cp.records.set(representation, rawInstance{
		name:        REPRESENTATION,
		MixedValues: []interface{}{sst.String(""), items, context},
	})
	cp.records.set(realItem, rawInstance{
		name:        "REAL_REPRESENTATION_ITEM",
		MixedValues: []interface{}{sst.String("saved view scale"), sst.Double(45.0)},
	})

	cp.mapPropertyDefinitionRepresentations()

	assert.Equal(t, []sst.Term{sst.Double(45.0)}, partDesign.GetObjects(property))
	assert.False(t, partDesign.CheckTriple(property, representation))
	assert.True(t, cp.consumedIRNodes[relationship])
	assert.True(t, cp.consumedIRNodes[representation])
	assert.True(t, cp.consumedIRNodes[realItem])

	cp.removeConsumedIRNodes()
	assert.Zero(t, representation.TripleCount())
	assert.Zero(t, realItem.TripleCount())
	assert.NotZero(t, property.TripleCount())
}

func TestMapPropertyDefinitionRepresentationsCollapsesMixedPMIValuesAtomically(t *testing.T) {
	graph := newTestGraph(t)
	cp := newConversionParameters(graph, newTestRecords(graph))
	relationship := graph.CreateIRINode("property-definition-representation")
	property := graph.CreateIRINode("property-definition", lci.PropertyDefinition)
	partDesign := graph.CreateIRINode("product-definition", sso.PartDesign)
	representation := graph.CreateIRINode("representation", rep.Representation)
	context := graph.CreateIRINode("representation-context", rep.RepresentationContext)
	integerItem := graph.CreateIRINode("annotation-count", rep.IntegerRepresentationItem)
	realItem := graph.CreateIRINode("saved-view-scale", rep.RealRepresentationItem)
	quantity := graph.CreateIRINode("curve-length", qau.Length, rep.MeasureRepresentationItem)
	items := newRawList(integerItem, realItem, quantity)
	integerItem.AddStatement(rep.IntegerRepresentationItem_value, sst.Double(14.0))
	realItem.AddStatement(rep.DoubleValue, sst.Double(1.1476321174))
	quantity.AddStatement(qau.MilliMetre, sst.Double(0.0))
	for _, item := range []sst.IBNode{integerItem, realItem, quantity} {
		representation.AddStatement(rep.Item, item)
	}
	representation.AddStatement(rep.ContextOfItems, context)

	cp.records.set(relationship, rawInstance{
		name:        PROPERTY_DEFINITION_REPRESENTATION,
		MixedValues: []interface{}{property, representation},
	})
	cp.records.set(property, rawInstance{
		name:        PROPERTY_DEFINITION,
		MixedValues: []interface{}{sst.String("pmi validation property"), sst.String(""), partDesign},
	})
	cp.records.set(partDesign, rawInstance{name: PRODUCT_DEFINITION})
	cp.records.set(representation, rawInstance{
		name:        REPRESENTATION,
		MixedValues: []interface{}{sst.String(""), items, context},
	})
	cp.records.set(integerItem, rawInstance{
		name:        INTEGER_REPRESENTATION_ITEM,
		MixedValues: []interface{}{sst.String("number of annotations"), sst.Double(14.0)},
	})
	cp.records.set(realItem, rawInstance{
		name:        "REAL_REPRESENTATION_ITEM",
		MixedValues: []interface{}{sst.String("saved view scale"), sst.Double(1.1476321174)},
	})
	cp.records.set(quantity, rawInstance{name: MEASURE_REPRESENTATION_ITEM})

	cp.mapPropertyDefinitionRepresentations()

	assert.Equal(t, []sst.Term{sst.Double(14.0)}, partDesign.GetObjects(integerItem))
	assert.Equal(t, []sst.Term{sst.Double(1.1476321174)}, partDesign.GetObjects(realItem))
	assert.Equal(t, []sst.Term{quantity}, partDesign.GetObjects(property))
	for _, scalarPredicate := range []sst.IBNode{integerItem, realItem} {
		assert.True(t, hasObject(scalarPredicate, rdf.Type, lci.PropertyDefinition))
		assert.False(t, hasObject(scalarPredicate, rdf.Type, owl.DatatypeProperty))
		assert.NotContains(t, scalarPredicate.GetObjects(rdfs.SubPropertyOf), owl.TopDataProperty)
	}
	assert.False(t, hasObject(quantity, rdf.Type, lci.PropertyDefinition))
	assert.Empty(t, integerItem.GetObjects(rep.IntegerRepresentationItem_value))
	assert.Empty(t, integerItem.GetObjects(rdf.Value))
	assert.Empty(t, realItem.GetObjects(rep.DoubleValue))
	assert.True(t, cp.consumedIRNodes[relationship])
	assert.True(t, cp.consumedIRNodes[representation])
	assert.False(t, cp.consumedIRNodes[integerItem])
	assert.False(t, cp.consumedIRNodes[realItem])
	assert.False(t, cp.consumedIRNodes[quantity])
}

func TestMapPropertyDefinitionRepresentationsFollowsProductDefinitionShape(t *testing.T) {
	graph := newTestGraph(t)
	cp := newConversionParameters(graph, newTestRecords(graph))
	propertyDefinitionRepresentation := graph.CreateIRINode("property-definition-representation")
	propertyDefinition := graph.CreateIRINode("property-definition")
	productDefinitionShape := graph.CreateIRINode("product-definition-shape")
	partDesign := graph.CreateIRINode("product-definition", sso.PartDesign)
	representation := graph.CreateIRINode("representation", rep.ShapeRepresentation)
	quantity := graph.CreateIRINode("quantity", qau.Length, rep.MeasureRepresentationItem)
	representation.AddStatement(rep.Item, quantity)

	cp.records.set(propertyDefinitionRepresentation, rawInstance{
		name:        PROPERTY_DEFINITION_REPRESENTATION,
		MixedValues: []interface{}{propertyDefinition, representation},
	})
	cp.records.set(propertyDefinition, rawInstance{
		name: PROPERTY_DEFINITION,
		MixedValues: []interface{}{
			sst.String("validation property"),
			sst.String(""),
			productDefinitionShape,
		},
	})
	cp.records.set(productDefinitionShape, rawInstance{
		name: PRODUCT_DEFINITION_SHAPE,
		MixedValues: []interface{}{
			sst.String(""),
			sst.String(""),
			partDesign,
		},
	})
	cp.records.set(partDesign, rawInstance{name: PRODUCT_DEFINITION})
	cp.records.set(representation, rawInstance{name: SHAPE_REPRESENTATION})

	cp.mapPropertyDefinitionRepresentations()

	assert.True(t, partDesign.CheckTriple(propertyDefinition, representation))
	assert.False(t, partDesign.CheckTriple(propertyDefinition, quantity))
	assert.False(t, cp.consumedIRNodes[representation])
}

func TestMapPropertyDefinitionRepresentationsConnectsCharacterizedItem(t *testing.T) {
	graph := newTestGraph(t)
	cp := newConversionParameters(graph, newTestRecords(graph))
	relationship := graph.CreateIRINode("property-definition-representation")
	property := graph.CreateIRINode("property-definition", lci.PropertyDefinition)
	association := graph.CreateIRINode("association", rep.CharacterizedItemWithinRepresentation)
	representation := graph.CreateIRINode("pmi-representation", rep.Representation)
	description := graph.CreateIRINode("description", rep.DescriptiveRepresentationItem)
	context := graph.CreateIRINode("context", rep.RepresentationContext)
	items := newRawList(description)
	representation.AddStatement(rep.ContextOfItems, context)
	representation.AddStatement(rep.Item, description)

	cp.records.set(relationship, rawInstance{
		name:        PROPERTY_DEFINITION_REPRESENTATION,
		MixedValues: []interface{}{property, representation},
	})
	cp.records.set(property, rawInstance{
		name:        PROPERTY_DEFINITION,
		MixedValues: []interface{}{sst.String("pmi validation property"), sst.String(""), association},
	})
	cp.records.set(association, rawInstance{name: CHARACTERIZED_ITEM_WITHIN_REPRESENTATION})
	cp.records.set(representation, rawInstance{
		name:        REPRESENTATION,
		MixedValues: []interface{}{sst.String(""), items, context},
	})
	cp.records.set(description, rawInstance{name: "DESCRIPTIVE_REPRESENTATION_ITEM"})

	cp.mapPropertyDefinitionRepresentations()

	assert.True(t, association.CheckTriple(property, representation))
	assert.True(t, cp.consumedIRNodes[relationship])
	assert.False(t, cp.consumedIRNodes[representation])
}

func TestMapPropertyDefinitionRepresentationsRejectsNonProductOwner(t *testing.T) {
	graph := newTestGraph(t)
	cp := newConversionParameters(graph, newTestRecords(graph))
	relationship := graph.CreateIRINode("property-definition-representation")
	property := graph.CreateIRINode("property-definition")
	productDefinitionShape := graph.CreateIRINode("product-definition-shape")
	shapeAspect := graph.CreateIRINode("shape-aspect", sso.ShapeElement)
	representation := graph.CreateIRINode("representation")

	cp.records.set(relationship, rawInstance{
		name:        PROPERTY_DEFINITION_REPRESENTATION,
		MixedValues: []interface{}{property, representation},
	})
	cp.records.set(property, rawInstance{
		name:        PROPERTY_DEFINITION,
		MixedValues: []interface{}{sst.String("validation property"), sst.String(""), productDefinitionShape},
	})
	cp.records.set(productDefinitionShape, rawInstance{
		name:        PRODUCT_DEFINITION_SHAPE,
		MixedValues: []interface{}{sst.String(""), sst.String(""), shapeAspect},
	})
	cp.records.set(shapeAspect, rawInstance{name: SHAPE_ASPECT})

	cp.mapPropertyDefinitionRepresentations()

	assert.False(t, shapeAspect.CheckTriple(property, representation))
	assert.False(t, cp.consumedIRNodes[relationship])
}

func TestMapPropertyDefinitionRepresentationsConnectsSingleOccurrence(t *testing.T) {
	graph := newTestGraph(t)
	cp := newConversionParameters(graph, newTestRecords(graph))
	relationship := graph.CreateIRINode("property-definition-representation")
	property := graph.CreateIRINode("property-definition")
	productDefinitionShape := graph.CreateIRINode("product-definition-shape")
	nextOccurrence := graph.CreateIRINode("next-occurrence")
	singleOccurrence := graph.CreateIRINode("single-occurrence", sso.SingleOccurrence)
	representation := graph.CreateIRINode("representation")

	cp.records.set(relationship, rawInstance{
		name:        PROPERTY_DEFINITION_REPRESENTATION,
		MixedValues: []interface{}{property, representation},
	})
	cp.records.set(property, rawInstance{
		name:        PROPERTY_DEFINITION,
		MixedValues: []interface{}{sst.String("validation property"), sst.String(""), productDefinitionShape},
	})
	cp.records.set(productDefinitionShape, rawInstance{
		name:        PRODUCT_DEFINITION_SHAPE,
		MixedValues: []interface{}{sst.String(""), sst.String(""), nextOccurrence},
	})
	cp.records.set(nextOccurrence, rawInstance{name: NEXT_ASSEMBLY_USAGE_OCCURRENCE})
	cp.singleOccurrenceMap[nextOccurrence] = singleOccurrence

	cp.mapPropertyDefinitionRepresentations()

	assert.True(t, singleOccurrence.CheckTriple(property, representation))
	assert.True(t, cp.consumedIRNodes[relationship])
}

func TestMapPropertyDefinitionRepresentationsConnectsShapeElement(t *testing.T) {
	for _, relationshipName := range []string{
		PROPERTY_DEFINITION_REPRESENTATION,
		SHAPE_DEFINITION_REPRESENTATION,
	} {
		t.Run(relationshipName, func(t *testing.T) {
			graph := newTestGraph(t)
			cp := newConversionParameters(graph, newTestRecords(graph))
			relationship := graph.CreateIRINode("definition-representation")
			property := graph.CreateIRINode("property-definition")
			shapeElement := graph.CreateIRINode("shape-aspect", sso.ShapeElement)
			representation := graph.CreateIRINode("representation")

			cp.records.set(relationship, rawInstance{
				name:        relationshipName,
				MixedValues: []interface{}{property, representation},
			})
			cp.records.set(property, rawInstance{
				name:        PROPERTY_DEFINITION,
				MixedValues: []interface{}{sst.String("validation property"), sst.String(""), shapeElement},
			})
			cp.records.set(shapeElement, rawInstance{name: SHAPE_ASPECT})

			cp.mapPropertyDefinitionRepresentations()

			assert.True(t, shapeElement.CheckTriple(property, representation))
			assert.True(t, cp.consumedIRNodes[relationship])
		})
	}
}

func TestParsePropertyDefinitionPreservesShapeElementSemanticText(t *testing.T) {
	for _, tc := range []struct {
		entity string
		typ    sst.Elementer
	}{
		{SHAPE_ASPECT, sso.ShapeElement},
		{"COMPOSITE_SHAPE_ASPECT", sso.CompositeShapeElement},
		{"COMPOSITE_GROUP_SHAPE_ASPECT", sso.CompositeGroupShapeElement},
	} {
		t.Run(tc.entity, func(t *testing.T) {
			data := strings.Replace(shapeAspectOfProductDefinitionShapeP21, "#9=SHAPE_ASPECT", "#9="+tc.entity, 1)
			data = strings.Replace(data, "DATA;", `DATA;
#10=PROPERTY_DEFINITION('semantic text','property description',#9);
#11=REPRESENTATION_CONTEXT('','');
#12=DESCRIPTIVE_REPRESENTATION_ITEM('','7x');
#13=REPRESENTATION('',(#12),#11);
#14=PROPERTY_DEFINITION_REPRESENTATION(#10,#13);
#15=ID_ATTRIBUTE('semantic-id',#10);
#16=ITEM_IDENTIFIED_REPRESENTATION_USAGE('presentation link','',#10,#13,#12);
`, 1)
			graph, err := Import(bufio.NewReader(strings.NewReader(data)), log.New(io.Discard, "", 0))
			require.NoError(t, err)
			t.Cleanup(graph.Stage().Close)

			properties := nodesOfType(t, graph, lci.PropertyDefinition)
			require.Len(t, properties, 1)
			property := properties[0]
			assert.True(t, property.CheckTriple(rdfs.Label, sst.String("semantic text")))
			assert.True(t, property.CheckTriple(rdfs.Comment, sst.String("property description")))
			assert.True(t, property.CheckTriple(sso.ID, sst.String("semantic-id")))

			owners := nodesOfType(t, graph, tc.typ)
			require.Len(t, owners, 1)
			representations := nodesOfType(t, graph, rep.Representation)
			require.Len(t, representations, 1, "descriptive representations must not be collapsed")
			assert.True(t, owners[0].CheckTriple(property, representations[0]))
			items := nodesOfType(t, graph, rep.DescriptiveRepresentationItem)
			require.Len(t, items, 1)
			assert.True(t, representations[0].CheckTriple(rep.Item, items[0]))
			assert.True(t, items[0].CheckTriple(rdfs.Comment, sst.String("7x")))

			var presentationLinks int
			require.NoError(t, property.ForAll(func(_ int, subject, predicate sst.IBNode, object sst.Term) error {
				if subject == property && predicate.CheckTriple(rdfs.SubPropertyOf, sso.RepresentationItemUsage) {
					presentationLinks++
					assert.Equal(t, items[0], object)
					assert.True(t, predicate.CheckTriple(sso.ItemIdentifiedRepresentationUsage, representations[0]))
				}
				return nil
			}))
			assert.Equal(t, 1, presentationLinks, "lifting must preserve references to the property node")
			parts := nodesOfType(t, graph, sso.Part_PartDesign)
			require.Len(t, parts, 1)
			assert.Empty(t, parts[0].GetObjects(property), "the property belongs to the shape element, not its part")
		})
	}
}

func TestCollapseSingleUseObjectPropertyPunningReplacesWithBaseProperty(t *testing.T) {
	graph := newTestGraph(t)
	cp := newConversionParameters(graph, newTestRecords(graph))
	owner := graph.CreateIRINode("owner")
	representation := graph.CreateIRINode("representation")
	property := graph.CreateIRINode("generated-relationship")
	propertyFragment := property.Fragment()

	property.AddStatement(rdf.Type, owl.ObjectProperty)
	property.AddStatement(rdfs.SubPropertyOf, rep.ShapeRepresentationRelationship)
	owner.AddStatement(property, representation)

	baseProperty, ok := metadataFreeObjectPropertyBase(property)
	require.True(t, ok)
	assert.True(t, baseProperty.Is(rep.ShapeRepresentationRelationship))
	cp.collapseSingleUseObjectPropertyPunning(graph)

	assert.True(t, owner.CheckTriple(rep.ShapeRepresentationRelationship, representation))

	var turtle bytes.Buffer
	require.NoError(t, graph.RdfWrite(&turtle, sst.RdfFormatTurtle))
	assert.NotContains(t, turtle.String(), propertyFragment)
}

func TestCollapseSingleUseObjectPropertyPunningKeepsMetadataProperty(t *testing.T) {
	graph := newTestGraph(t)
	cp := newConversionParameters(graph, newTestRecords(graph))
	owner := graph.CreateIRINode("owner")
	representation := graph.CreateIRINode("representation")
	property := graph.CreateIRINode("property-definition-representation")

	property.AddStatement(rdf.Type, owl.ObjectProperty)
	property.AddStatement(rdfs.SubPropertyOf, rep.ShapeRepresentationRelationship)
	property.AddStatement(rdfs.Label, sst.String("validation property"))
	owner.AddStatement(property, representation)

	cp.collapseSingleUseObjectPropertyPunning(graph)

	assert.False(t, owner.CheckTriple(rep.ShapeRepresentationRelationship, representation))
	assert.True(t, owner.CheckTriple(property, representation))
	assert.True(t, hasObject(property, rdf.Type, owl.ObjectProperty))
}

func TestCollapseSingleUseObjectPropertyPunningDoesNotMaterializeSelectTypes(t *testing.T) {
	graph := newTestGraph(t)
	cp := newConversionParameters(graph, newTestRecords(graph))
	owner := graph.CreateIRINode("owner", sso.ShapeElement)
	callout := graph.CreateIRINode("callout", rep.DraughtingCallout)
	property := graph.CreateIRINode("generated-draughting-model-item-usage")

	property.AddStatement(rdf.Type, owl.ObjectProperty)
	property.AddStatement(rdfs.SubPropertyOf, sso.DraughtingModelItemUsage)
	owner.AddStatement(property, callout)

	cp.collapseSingleUseObjectPropertyPunning(graph)

	assert.True(t, owner.CheckTriple(sso.DraughtingModelItemUsage, callout))
	assert.False(t, hasObject(owner, rdf.Type, sso.DraughtingModelItemDefinition), "select-domain classes are ontology constraints, not final instance types")
	assert.False(t, hasObject(callout, rdf.Type, sso.DraughtingModelItemAssociationSelect), "select-range classes are ontology constraints, not final instance types")
}

func TestDraughtingModelItemAssociationWithPlaceholderKeepsUsedRepresentation(t *testing.T) {
	graph := newTestGraph(t)
	cp := newConversionParameters(graph, newTestRecords(graph))
	association := graph.CreateIRINode("draughting-association-with-placeholder")
	definition := graph.CreateIRINode("definition", sso.ShapeElement)
	representation := graph.CreateIRINode("draughting-model", rep.DraughtingModel)
	callout := graph.CreateIRINode("callout", rep.DraughtingCallout)
	placeholder := graph.CreateIRINode("placeholder", rep.AnnotationPlaceholderOccurrence)

	cp.records.set(association, rawInstance{
		name: "DRAUGHTING_MODEL_ITEM_ASSOCIATION_WITH_PLACEHOLDER",
		MixedValues: []interface{}{
			sst.String("PMI representation to presentation link"),
			sst.String(""),
			definition,
			representation,
			callout,
			placeholder,
		},
	})
	entity := cp.ontologyEntity("DRAUGHTING_MODEL_ITEM_ASSOCIATION_WITH_PLACEHOLDER")
	require.NotNil(t, entity.ontologyObject)

	cp.mapOntologyObjectPropertyInstance(association, entity)

	assert.True(t, definition.CheckTriple(association, callout))
	assert.Contains(t, association.GetObjects(sso.ItemIdentifiedRepresentationUsage), representation)
	assert.Contains(t, association.GetObjects(sso.DraughtingModelItemUsage_annotation_placeholder), placeholder)
	assert.True(t, hasObject(association, rdfs.SubPropertyOf, sso.DraughtingModelItemAssociationWithPlaceholder))
}

func TestParseConsumesOrientedEdgeWrappersFromFinalGraph(t *testing.T) {
	graph := parseAS1EC214Fixture(t)

	assert.Empty(t, nodesOfType(t, graph, rep.OrientedEdge), "rep:OrientedEdge is ssmeta:DummyStepIrClass and should be consumed into edgeList/orientationList")
}

func TestParseRemovesConsumedOrientedEdgeRawAttributeCollections(t *testing.T) {
	graph := parseAS1EC214Fixture(t)
	var turtle bytes.Buffer

	require.NoError(t, graph.RdfWrite(&turtle, sst.RdfFormatTurtle))
	assert.NotContains(t, turtle.String(), "rdf:first \"\" ;\n  rdf:rest ( ssmeta:derivedValue ssmeta:derivedValue :", "consumed oriented-edge parser attribute collections should not leak into final RDF")
}

// sso:dimensionalLocation and sso:DimensionalSizeWithPath both claim the STEP name
// DIMENSIONAL_LOCATION and neither specializes the other, so the entity map has to
// settle it itself. Repeated because the traversal order that would otherwise
// settle it is a Go map's.
func TestParseMapsDimensionalLocationToItsOwnPropertyOnEveryRun(t *testing.T) {
	for range 12 {
		graph, err := Import(bufio.NewReader(strings.NewReader(dimensionalLocationP21)), log.New(io.Discard, "", 0))

		require.NoError(t, err)
		require.NotNil(t, graph)
		assert.True(t, graphHasPredicate(t, graph, sso.DimensionalLocation),
			"the element named after the STEP entity is the one it maps to")
	}
}

func TestFoldStepEntityNameMatchesAnEntityAgainstItsElement(t *testing.T) {
	assert.Equal(t, foldStepEntityName("DIMENSIONAL_LOCATION"), foldStepEntityName("dimensionalLocation"))
	assert.NotEqual(t, foldStepEntityName("DIMENSIONAL_LOCATION"), foldStepEntityName("DimensionalSizeWithPath"))
}

// #15 is a complex instance whose members include UNCERTAINTY_MEASURE_WITH_UNIT,
// and only that member's name selects the uncertainty mapping. Repeated because
// the order the members are visited in is a Go map's.
func TestParseTypesAComplexUncertaintyMeasureOnEveryRun(t *testing.T) {
	for range 12 {
		graph, err := Import(bufio.NewReader(strings.NewReader(complexUncertaintyMeasureP21)), log.New(io.Discard, "", 0))

		require.NoError(t, err)
		require.NotNil(t, graph)
		assert.Len(t, allNodesOfType(t, graph, rep.UncertaintyMeasureWithUnit), 1)
	}
}

func TestParseToleratesRepresentationRelationshipWithLiteralRelatedRepresentation(t *testing.T) {
	graph, err := Import(bufio.NewReader(strings.NewReader(as1EC214With(t,
		"REPRESENTATION_RELATIONSHIP('','',#578,#44)",
		"REPRESENTATION_RELATIONSHIP('','','x',#44)"))), nil)

	require.NoError(t, err)
	require.NotNil(t, graph)
}

func TestParseToleratesRepresentationRelationshipWithTooFewAttributes(t *testing.T) {
	graph, err := Import(bufio.NewReader(strings.NewReader(as1EC214With(t,
		"REPRESENTATION_RELATIONSHIP('','',#578,#44)",
		"REPRESENTATION_RELATIONSHIP($,'')"))), nil)

	require.NoError(t, err)
	require.NotNil(t, graph)
}

// as1EC214With returns the AS1 fixture with one entity rewritten, for exercising
// a mapping pass against an attribute shape no conformant file produces.
func as1EC214With(t testing.TB, entity, replacement string) string {
	t.Helper()

	source, err := os.ReadFile("testdata/as1-ec-214.stp")
	require.NoError(t, err)
	require.Contains(t, string(source), entity)
	return strings.Replace(string(source), entity, replacement, 1)
}

func parseAS1EC214Fixture(t testing.TB) sst.NamedGraph {
	t.Helper()
	return parseFixture(t, "as1-ec-214.stp")
}

func TestApplyMappedAttributesMapsSSTLiteralsIntoStatements(t *testing.T) {
	graph := newTestGraph(t)
	cp := newConversionParameters(graph, newTestRecords(graph))
	node := graph.CreateIRINode("subject")

	cp.applyMappedAttributes(
		node,
		[]sst.IBNode{
			vocabularyNode(t, graph, rdfs.Label),
			vocabularyNode(t, graph, rdfs.Comment),
			vocabularyNode(t, graph, rdf.Value),
		},
		[]interface{}{
			sst.String("part name"),
			sst.Double(12.5),
			sst.IntegerOf(3),
		},
	)

	assert.Contains(t, node.GetObjects(rdfs.Label), sst.String("part name"))
	assert.Contains(t, node.GetObjects(rdfs.Comment), sst.Double(12.5))
	assert.Contains(t, node.GetObjects(rdf.Value), sst.IntegerOf(3))
}

func TestApplyMappedAttributesIgnoresExtraRawValuesWithoutMappedOntologyAttributes(t *testing.T) {
	graph := newTestGraph(t)
	cp := newConversionParameters(graph, newTestRecords(graph))
	node := graph.CreateIRINode("subject")
	extraCollection := newRawList(graph.CreateIRINode("extra"))

	require.NotPanics(t, func() {
		cp.applyMappedAttributes(
			node,
			[]sst.IBNode{
				vocabularyNode(t, graph, rdfs.Label),
				vocabularyNode(t, graph, rdfs.Comment),
				vocabularyNode(t, graph, rdf.Value),
			},
			[]interface{}{
				sst.String("mapped label"),
				sst.String("mapped comment"),
				sst.IntegerOf(42),
				extraCollection,
			},
		)
	})

	assert.Contains(t, node.GetObjects(rdfs.Label), sst.String("mapped label"))
	assert.Contains(t, node.GetObjects(rdfs.Comment), sst.String("mapped comment"))
	assert.Contains(t, node.GetObjects(rdf.Value), sst.IntegerOf(42))
}

func TestApplyMappedAttributesDoesNotEmitSpecialAttributeMarkers(t *testing.T) {
	graph := newTestGraph(t)
	cp := newConversionParameters(graph, newTestRecords(graph))
	node := graph.CreateIRINode("subject")
	specialValue := newRawList(graph.CreateIRINode("qualifier"))

	cp.applyMappedAttributes(
		node,
		[]sst.IBNode{vocabularyNode(t, graph, ssmeta.StepImMapAttributeSpecial)},
		[]interface{}{specialValue},
	)

	assert.Empty(t, node.GetObjects(ssmeta.StepImMapAttributeSpecial), "special mapping markers should be consumed, not emitted as predicates")
}

func TestAssignComplexOntologyTypesDoesNotEmitOptionClassAsFinalType(t *testing.T) {
	graph := newTestGraph(t)
	cp := newConversionParameters(graph, newTestRecords(graph))
	node := graph.CreateIRINode("complex")
	repGraph := graph.Stage().CreateNamedGraph(sst.IRI(rep.REPVocabulary.BaseIRI))
	optionClass := repGraph.CreateIRINode("MeasureRepresentationItem", ssmeta.OptionClass)
	cp.collectComplexNodes[node] = []sst.IBNode{optionClass}

	cp.assignComplexOntologyTypes()

	assert.False(t, hasObject(node, rdf.Type, rep.MeasureRepresentationItem), "option classes should not survive as final rdf:type")
}

func TestApplyBasicAttributesMapsDirectAttributes(t *testing.T) {
	graph := newTestGraph(t)
	cp := newConversionParameters(graph, newTestRecords(graph))
	target := graph.CreateIRINode("shape-element")
	cp.records.set(graph.CreateIRINode("id-attribute"), rawInstance{
		name:        ID_ATTRIBUTE,
		MixedValues: []interface{}{sst.String("shape_aspect.1"), target},
	})
	cp.records.set(graph.CreateIRINode("description-attribute"), rawInstance{
		name:        DESCRIPTION_ATTRIBUTE,
		MixedValues: []interface{}{sst.String("datum feature"), target},
	})
	cp.records.set(graph.CreateIRINode("name-attribute"), rawInstance{
		name:        NAME_ATTRIBUTE,
		MixedValues: []interface{}{sst.String("Feature A"), target},
	})

	cp.applyBasicAttributes()

	assert.Contains(t, target.GetObjects(sso.ID), sst.String("shape_aspect.1"))
	assert.Empty(t, target.GetObjects(lci.IdentificationByLiteral))
	assert.Contains(t, target.GetObjects(rdfs.Comment), sst.String("datum feature"))
	assert.Contains(t, target.GetObjects(rdfs.Label), sst.String("Feature A"))
}

func TestApplyBasicAttributesMapsAggregateAndGenericAssignments(t *testing.T) {
	graph := newTestGraph(t)
	cp := newConversionParameters(graph, newTestRecords(graph))
	firstTarget := graph.CreateIRINode("first-target")
	secondTarget := graph.CreateIRINode("second-target")
	genericAttribute := graph.CreateIRINode("generic-attribute")
	secondGenericAttribute := graph.CreateIRINode("second-generic-attribute")

	cp.records.set(graph.CreateIRINode("aggregate-id"), rawInstance{
		name: AGGREGATE_ID_ATTRIBUTE,
		MixedValues: []interface{}{
			sst.String("group.1"),
			newRawList(firstTarget, secondTarget),
		},
	})
	cp.records.set(genericAttribute, rawInstance{
		name:        GENERIC_ATTRIBUTE,
		MixedValues: []interface{}{sst.String("first note"), sst.String("note")},
	})
	cp.records.set(secondGenericAttribute, rawInstance{
		name:        GENERIC_ATTRIBUTE,
		MixedValues: []interface{}{sst.String("second note"), sst.String("note")},
	})
	cp.records.set(graph.CreateIRINode("generic-assignment"), rawInstance{
		name:        GENERIC_ATTRIBUTE_ASSIGNMENT,
		MixedValues: []interface{}{genericAttribute, firstTarget},
	})
	cp.records.set(graph.CreateIRINode("generic-list-assignment"), rawInstance{
		name: GENERIC_ATTRIBUTE_LIST_ASSIGNMENT,
		MixedValues: []interface{}{
			sst.String("notes"),
			secondTarget,
			newRawList(genericAttribute, secondGenericAttribute),
		},
	})

	cp.applyBasicAttributes()

	assert.Contains(t, firstTarget.GetObjects(sso.ID), sst.String("group.1"))
	assert.Contains(t, secondTarget.GetObjects(sso.ID), sst.String("group.1"))
	assert.Contains(t, firstTarget.GetObjects(rdfs.Comment), sst.String("first note"))
	assert.ElementsMatch(t,
		[]sst.Term{sst.String("first note"), sst.String("second note")},
		secondTarget.GetObjects(rdfs.Comment),
	)
}

func TestReplaceArrangedPartOfWithHasArrangedPartOnlyKeepsIndividualChildren(t *testing.T) {
	graph := newTestGraph(t)
	cp := newConversionParameters(graph, newTestRecords(graph))
	parent := graph.CreateIRINode("part-design", sso.PartDesign)
	shapeElement := graph.CreateIRINode("shape-element", sso.ShapeElement)
	propertyDefinition := graph.CreateIRINode("property-definition", lci.PropertyDefinition)

	shapeElement.AddStatement(lci.ArrangedPartOf, parent)
	propertyDefinition.AddStatement(lci.ArrangedPartOf, parent)

	cp.replaceArrangedPartOfWithHasArrangedPart(graph)

	assert.Contains(t, parent.GetObjects(lci.HasArrangedPart), shapeElement)
	assert.NotContains(t, parent.GetObjects(lci.HasArrangedPart), propertyDefinition, "property definitions are not arranged parts")
	assert.Empty(t, shapeElement.GetObjects(lci.ArrangedPartOf), "final RDF should keep parent-to-child arranged-part navigation")
	assert.Empty(t, propertyDefinition.GetObjects(lci.ArrangedPartOf), "invalid arrangedPartOf mappings should be consumed, not inverted")
}

func TestApplyMappedCollectionAttributeKeepsEveryMemberOfMixedAggregate(t *testing.T) {
	graph := newTestGraph(t)
	cp := newConversionParameters(graph, newTestRecords(graph))
	owner := graph.CreateIRINode("owner")
	referenced := graph.CreateIRINode("referenced")
	collection := newRawList(sst.Double(1.5), referenced)
	attribute, err := sst.StaticDictionary().IBNodeByVocabulary(rep.Item)
	require.NoError(t, err)

	cp.applyMappedCollectionAttribute(owner, collection, attribute)

	objects := owner.GetObjects(rep.Item)
	assert.Contains(t, objects, sst.Double(1.5))
	assert.Contains(t, objects, referenced, "a real member must not drop the node members beside it")
}

func TestParseReportsInstancesWithFewerValuesThanMappedAttributes(t *testing.T) {
	source := strings.Replace(shapeAspectOfProductDefinitionShapeP21,
		"#9=SHAPE_ASPECT('feature','feature comment',#8,.T.);",
		"#9=SHAPE_ASPECT('feature','feature comment');\n#10=SHAPE_ASPECT('other','other comment');", 1)
	var messages []string
	graph, err := Import(bufio.NewReader(strings.NewReader(source)), errorReporterFunc(func(v ...interface{}) {
		messages = append(messages, fmt.Sprint(v...))
	}))
	require.NoError(t, err)
	t.Cleanup(graph.Stage().Close)

	require.Len(t, messages, 1, "report each STEP entity once, not once per instance")
	assert.Contains(t, messages[0], "WARNING: attribute count mismatch")
	assert.Contains(t, messages[0], "STEP entity: SHAPE_ASPECT")
	assert.Contains(t, messages[0], "Affected instances: 2")
	assert.Contains(t, messages[0], "mapped attributes: 4, values: 2")
}

func TestRawNodesReferencingFollowsNestedAggregates(t *testing.T) {
	graph := newTestGraph(t)
	cp := newConversionParameters(graph, newTestRecords(graph))
	owner := graph.CreateIRINode("owner")
	target := graph.CreateIRINode("target")
	inner := newRawList(target)
	cp.records.set(owner, rawInstance{name: "OWNER", MixedValues: []interface{}{newRawList(inner)}})

	assert.Equal(t, []sst.IBNode{owner}, cp.rawNodesReferencing(target),
		"a reference inside a LIST OF LIST must count, or a shared node looks referenced only once")
}

func TestParseReturnsConversionPanicAsError(t *testing.T) {
	err := recoverParsePanic(func() { panic(errors.New("boom")) })
	require.Error(t, err)
	assert.ErrorContains(t, err, "p21.Import failed: boom")

	assert.NoError(t, recoverParsePanic(func() {}))
}

func TestMapDraughtingModelItemAssociationUsesInheritedItemUsageShape(t *testing.T) {
	graph := newTestGraph(t)
	cp := newConversionParameters(graph, newTestRecords(graph))
	association := graph.CreateIRINode("draughting-association")
	definition := graph.CreateIRINode("definition", sso.ShapeElement)
	representation := graph.CreateIRINode("draughting-model", rep.DraughtingModel)
	callout := graph.CreateIRINode("callout", rep.DraughtingCallout)

	cp.records.set(association, rawInstance{
		name: DRAUGHTING_MODEL_ITEM_ASSOCIATION,
		MixedValues: []interface{}{
			sst.String(""),
			sst.String(""),
			definition,
			representation,
			callout,
		},
	})
	entity := cp.ontologyEntity(DRAUGHTING_MODEL_ITEM_ASSOCIATION)
	require.NotNil(t, entity.ontologyObject)

	cp.mapOntologyObjectPropertyInstance(association, entity)
	cp.collapseSingleUseObjectPropertyPunning(graph)

	assert.True(t, definition.CheckTriple(association, callout))
	assert.Contains(t, association.GetObjects(sso.ItemIdentifiedRepresentationUsage), representation)
	assert.True(t, hasObject(association, rdfs.SubPropertyOf, sso.DraughtingModelItemUsage))
}

func TestMapDraughtingModelItemAssociationWithPlaceholderKeepsPlaceholderMetadata(t *testing.T) {
	graph := newTestGraph(t)
	cp := newConversionParameters(graph, newTestRecords(graph))
	association := graph.CreateIRINode("draughting-association-with-placeholder")
	definition := graph.CreateIRINode("definition", sso.ShapeElement)
	representation := graph.CreateIRINode("draughting-model", rep.DraughtingModel)
	callout := graph.CreateIRINode("callout", rep.DraughtingCallout)
	placeholder := graph.CreateIRINode("placeholder", rep.AnnotationPlaceholderOccurrence)

	cp.records.set(association, rawInstance{
		name: DRAUGHTING_MODEL_ITEM_ASSOCIATION_WITH_PLACEHOLDER,
		MixedValues: []interface{}{
			sst.String(""),
			sst.String(""),
			definition,
			representation,
			callout,
			placeholder,
		},
	})
	entity := cp.ontologyEntity(DRAUGHTING_MODEL_ITEM_ASSOCIATION_WITH_PLACEHOLDER)
	require.NotNil(t, entity.ontologyObject)

	cp.mapOntologyObjectPropertyInstance(association, entity)
	cp.collapseSingleUseObjectPropertyPunning(graph)

	assert.True(t, definition.CheckTriple(association, callout), "placeholder metadata requires the punned property to remain")
	assert.True(t, hasObject(association, rdfs.SubPropertyOf, sso.DraughtingModelItemAssociationWithPlaceholder))
	assert.Contains(t, association.GetObjects(sso.DraughtingModelItemUsage_annotation_placeholder), placeholder)
}

func TestSearchNodeUsesReverseReferenceIndex(t *testing.T) {
	graph := newTestGraph(t)
	cp := newConversionParameters(graph, newTestRecords(graph))
	target := graph.CreateIRINode("target")
	directOwner := graph.CreateIRINode("direct-owner")
	collectionOwner := graph.CreateIRINode("collection-owner")
	other := graph.CreateIRINode("other")

	cp.records.set(directOwner, rawInstance{
		name:        "DIRECT_OWNER",
		MixedValues: []interface{}{target},
	})
	cp.records.set(collectionOwner, rawInstance{
		name:        "COLLECTION_OWNER",
		MixedValues: []interface{}{newRawList(other, target)},
	})

	assert.ElementsMatch(t, []sst.IBNode{directOwner, collectionOwner}, cp.rawNodesReferencing(target))
	assert.ElementsMatch(t, []sst.IBNode{directOwner, collectionOwner}, cp.rawReferenceIndex[target])
}

func newTestGraph(t testing.TB) sst.NamedGraph {
	t.Helper()

	stage := sst.OpenStage(sst.DefaultTriplexMode)
	require.NotNil(t, stage)
	graph := stage.CreateNamedGraph("")
	require.NotNil(t, graph)
	return graph
}

func vocabularyNode(t testing.TB, graph sst.NamedGraph, element sst.Elementer) sst.IBNode {
	t.Helper()

	node, err := graph.Stage().IBNodeByVocabulary(element)
	require.NoError(t, err)
	require.NotNil(t, node)
	return node
}

func nodesOfType(t testing.TB, graph sst.NamedGraph, typ sst.Elementer) []sst.IBNode {
	t.Helper()

	var nodes []sst.IBNode
	require.NoError(t, graph.ForIRINodes(func(node sst.IBNode) error {
		for _, object := range node.GetObjects(rdf.Type) {
			if typeNode, ok := object.(sst.IBNode); ok && typeNode.Is(typ) {
				nodes = append(nodes, node)
				break
			}
		}
		return nil
	}))
	return nodes
}

func nodeOfTypeWithLiteral(t testing.TB, graph sst.NamedGraph, typ sst.Elementer, predicate sst.Node, literal sst.Literal) sst.IBNode {
	t.Helper()

	for _, node := range nodesOfType(t, graph, typ) {
		if containsLiteral(node.GetObjects(predicate), literal) {
			return node
		}
	}
	return nil
}

func allNodesOfType(t testing.TB, graph sst.NamedGraph, typ sst.Elementer) []sst.IBNode {
	t.Helper()

	var nodes []sst.IBNode
	require.NoError(t, graph.ForAllIBNodes(func(node sst.IBNode) error {
		for _, object := range node.GetObjects(rdf.Type) {
			if typeNode, ok := object.(sst.IBNode); ok && typeNode.Is(typ) {
				nodes = append(nodes, node)
				break
			}
		}
		return nil
	}))
	return nodes
}

func rawAttributeValues(t testing.TB, records *rawRecords) []interface{} {
	t.Helper()

	var values []interface{}
	for _, raw := range records.all() {
		values = append(values, raw.MixedValues...)
	}
	return values
}

func complexInstanceMembers(t testing.TB, records *rawRecords) []sst.IBNode {
	t.Helper()

	var members []sst.IBNode
	for _, complexMembers := range records.complexInstances() {
		members = append(members, complexMembers...)
	}
	return members
}

func hasObject(node sst.IBNode, predicate sst.Node, expected sst.Elementer) bool {
	for _, object := range node.GetObjects(predicate) {
		if objectNode, ok := object.(sst.IBNode); ok && objectNode.Is(expected) {
			return true
		}
	}
	return false
}

func containsLiteral(objects []sst.Term, expected sst.Literal) bool {
	for _, object := range objects {
		if object == expected {
			return true
		}
	}
	return false
}

func collectionMembers(t testing.TB, term sst.Term) []sst.Term {
	t.Helper()

	if literalCollection, ok := term.(sst.LiteralCollection); ok {
		members := make([]sst.Term, 0, literalCollection.MemberCount())
		literalCollection.ForMembers(func(_ int, literal sst.Literal) {
			members = append(members, literal)
		})
		return members
	}

	node, ok := term.(sst.IBNode)
	require.True(t, ok)
	collection, ok := node.AsCollection()
	require.True(t, ok)
	return collection.Members()
}

func assertLengthMeasureNode(t testing.TB, term sst.Term, expectedValue float64) {
	t.Helper()

	node, ok := term.(sst.IBNode)
	require.True(t, ok)
	assert.False(t, hasObject(node, rdf.Type, lci.PhysicalQuantity))
	assert.True(t, hasObject(node, rdf.Type, qau.Length))
	assert.Contains(t, node.GetObjects(qau.MilliMetre), sst.Double(expectedValue))
}

// Concurrent parses share the process-wide static dictionary, so a read path that
// writes back into it races. Only -race can see that; without it this still checks
// the parses agree.
func TestParseIsSafeForConcurrentUse(t *testing.T) {
	const parsers = 8
	counts := make([]int, parsers)
	var wg sync.WaitGroup
	for i := range parsers {
		wg.Add(1)
		go func() {
			defer wg.Done()
			graph, err := Import(bufio.NewReader(strings.NewReader(productDefinitionFormationWithSpecifiedSourceP21)), log.New(io.Discard, "", 0))
			if !assert.NoError(t, err) || !assert.NotNil(t, graph) {
				return
			}
			counts[i] = graph.IRINodeCount()
		}()
	}
	wg.Wait()

	for _, count := range counts {
		assert.Positive(t, count)
		assert.Equal(t, counts[0], count)
	}
}

func graphHasPredicate(t testing.TB, graph sst.NamedGraph, predicate sst.Elementer) bool {
	t.Helper()

	found := false
	require.NoError(t, graph.ForAllIBNodes(func(node sst.IBNode) error {
		return node.ForAll(func(_ int, s, p sst.IBNode, _ sst.Term) error {
			if node == s && p.Is(predicate) {
				found = true
			}
			return nil
		})
	}))
	return found
}

const nestedOrientedEdgeP21 = `ISO-10303-21;
HEADER;
FILE_DESCRIPTION(('oriented edges that wrap oriented edges'), '2;1');
FILE_NAME('demo', '2003-12-27T11:57:53', ('SST'), ('SST'), ' ', 'SST', ' ');
FILE_SCHEMA (('AP242_MANAGED_MODEL_BASED_3D_ENGINEERING_MIM_LF { 1 0 10303 442 1 1 4}'));
ENDSEC;
DATA;
#1=CARTESIAN_POINT('',(0.,0.,0.));
#2=CARTESIAN_POINT('',(1.,0.,0.));
#3=VERTEX_POINT('',#1);
#4=VERTEX_POINT('',#2);
#5=DIRECTION('',(1.,0.,0.));
#6=VECTOR('',#5,1.);
#7=LINE('',#1,#6);
#8=EDGE_CURVE('',#3,#4,#7,.T.);
#9=ORIENTED_EDGE('',*,*,#8,.F.);
#10=ORIENTED_EDGE('',*,*,#9,.F.);
#11=ORIENTED_EDGE('',*,*,#9,.T.);
#12=EDGE_LOOP('',(#10,#11,#9));
ENDSEC;
END-ISO-10303-21;
`

func TestParseFollowsNestedOrientedEdgesToTheirEdge(t *testing.T) {
	graph, err := Import(bufio.NewReader(strings.NewReader(nestedOrientedEdgeP21)), log.New(io.Discard, "", 0))
	require.NoError(t, err)

	edgeLoops := nodesOfType(t, graph, rep.EdgeLoop)
	require.Len(t, edgeLoops, 1)
	edgeLists := edgeLoops[0].GetObjects(rep.EdgeList)
	require.Len(t, edgeLists, 1)
	edges := collectionMembers(t, edgeLists[0])
	require.Len(t, edges, 3)
	for _, member := range edges {
		edge, ok := member.(sst.IBNode)
		require.True(t, ok)
		assert.True(t, hasObject(edge, rdf.Type, rep.EdgeCurve))
	}

	orientationLists := edgeLoops[0].GetObjects(rep.OrientationList)
	require.Len(t, orientationLists, 1)
	assert.Equal(t,
		[]sst.Term{sst.Boolean(true), sst.Boolean(false), sst.Boolean(false)},
		collectionMembers(t, orientationLists[0]),
	)
	assert.Empty(t, nodesOfType(t, graph, rep.OrientedEdge))
}

func TestNodeNameSeesTriplesCollectedDuringMapping(t *testing.T) {
	graph := newTestGraph(t)
	cp := newConversionParameters(graph, newTestRecords(graph))
	node := graph.CreateIRINode("node")
	cp.records.set(node, rawInstance{name: "NODE"})
	cp.collectMappedContent(graph)
	cp.addStatement(node, &rdfs.Label, sst.String("collected"))
	assert.Equal(t, "collected", cp.nodeName(node))
	require.NoError(t, cp.buildMappedContent())
	assert.Equal(t, "collected", cp.nodeName(node))
}

func TestWritesNamingDeletedNodesFailAsDeleted(t *testing.T) {
	graph := newTestGraph(t)
	cp := newConversionParameters(graph, newTestRecords(graph))
	node := graph.CreateIRINode("node")
	node.Delete()
	require.PanicsWithValue(t, sst.ErrNodeDeletedOrInvalid, func() {
		cp.addStatementIfMissing(node, &rdfs.Label, sst.String("x"))
	})
}
