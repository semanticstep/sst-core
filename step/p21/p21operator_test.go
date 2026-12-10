// Copyright Semantic STEP Technology GmbH, Germany & DCT Co., Ltd. Tianjin, China

package p21

import (
	"bufio"
	"fmt"
	"strings"
	"testing"

	"github.com/semanticstep/sst-core/sst"
	"github.com/semanticstep/sst-core/vocabularies/rdfs"
	"github.com/semanticstep/sst-core/vocabularies/rep"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// #10 is a true mirror: axis1 reverses x while axis3 stays +z.
const cartesianTransformationOperatorsP21 = `ISO-10303-21;
HEADER;
FILE_DESCRIPTION(('Cartesian transformation operators'),'2;1');
FILE_NAME('operators','2026-11-06T00:00:00',(''),(''),'','','');
FILE_SCHEMA(('AUTOMOTIVE_DESIGN { 1 0 10303 214 2 1 1}'));
ENDSEC;
DATA;
#1=DIRECTION('x reversed',(-1.,0.,0.));
#2=DIRECTION('y',(0.,1.,0.));
#3=DIRECTION('z',(0.,0.,1.));
#4=CARTESIAN_POINT('origin',(0.,-6.,0.));
#10=CARTESIAN_TRANSFORMATION_OPERATOR_3D('mirror','','described',#1,#2,#4,$,#3);
#11=CARTESIAN_TRANSFORMATION_OPERATOR_3D('scaled','','',#1,#2,#4,0.421875,#3);
#12=CARTESIAN_TRANSFORMATION_OPERATOR_3D('defaulted','','',$,$,#4,$,$);
#13=CARTESIAN_TRANSFORMATION_OPERATOR_2D('planar','','',#2,#3,#4,2.);
#14=CARTESIAN_TRANSFORMATION_OPERATOR('plain','','',#2,#3,#4,3.);
ENDSEC;
END-ISO-10303-21;
`

func TestParseKeepsCartesianTransformationOperatorAttributes(t *testing.T) {
	graph, err := Import(bufio.NewReader(strings.NewReader(cartesianTransformationOperatorsP21)), errorReporterFunc(func(v ...interface{}) {
		t.Errorf("Import: %s", fmt.Sprint(v...))
	}))
	require.NoError(t, err)
	t.Cleanup(graph.Stage().Close)

	label := func(node sst.IBNode) string {
		if node == nil {
			return ""
		}
		for _, object := range node.GetObjects(&rdfs.Label) {
			if text, ok := object.(sst.String); ok {
				return string(text)
			}
		}
		return ""
	}
	byLabel := func(class sst.Elementer) map[string]sst.IBNode {
		nodes := map[string]sst.IBNode{}
		for _, node := range nodesOfType(t, graph, class) {
			nodes[label(node)] = node
		}
		return nodes
	}
	operators3d := byLabel(&rep.CartesianTransformationOperator3d)
	require.Len(t, operators3d, 3)

	mirror := operators3d["mirror"]
	require.NotNil(t, mirror)
	assert.Equal(t, "x reversed", label(follow(mirror, &rep.Axis1)))
	assert.Equal(t, "y", label(follow(mirror, &rep.Axis2)))
	assert.Equal(t, "z", label(follow(mirror, &rep.Axis3)))
	assert.Equal(t, "origin", label(follow(mirror, &rep.LocalOrigin)))
	assert.Empty(t, mirror.GetObjects(&rep.Scale), "an omitted scale stays absent")
	assert.Equal(t, []sst.Term{sst.String("described")}, mirror.GetObjects(&rdfs.Comment))

	scaled := operators3d["scaled"]
	require.NotNil(t, scaled)
	assert.Equal(t, []sst.Term{sst.Double(0.421875)}, scaled.GetObjects(&rep.Scale))
	assert.Equal(t, "z", label(follow(scaled, &rep.Axis3)))

	defaulted := operators3d["defaulted"]
	require.NotNil(t, defaulted)
	assert.Equal(t, "origin", label(follow(defaulted, &rep.LocalOrigin)))
	assert.Nil(t, follow(defaulted, &rep.Axis1))
	assert.Nil(t, follow(defaulted, &rep.Axis2))
	assert.Nil(t, follow(defaulted, &rep.Axis3))

	planar := byLabel(&rep.CartesianTransformationOperator2d)["planar"]
	require.NotNil(t, planar)
	assert.Equal(t, "y", label(follow(planar, &rep.Axis1)))
	assert.Equal(t, "origin", label(follow(planar, &rep.LocalOrigin)))
	assert.Equal(t, []sst.Term{sst.Double(2)}, planar.GetObjects(&rep.Scale))

	plain := byLabel(&rep.CartesianTransformationOperator)["plain"]
	require.NotNil(t, plain)
	assert.Equal(t, "z", label(follow(plain, &rep.Axis2)))
	assert.Equal(t, []sst.Term{sst.Double(3)}, plain.GetObjects(&rep.Scale))
}
