// Copyright Semantic STEP Technology GmbH, Germany & DCT Co., Ltd. Tianjin, China

package p21

import (
	"strconv"
	"testing"

	"github.com/semanticstep/sst-core/sst"
	"github.com/semanticstep/sst-core/vocabularies/rep"
	"github.com/stretchr/testify/require"
)

func TestProcessShapeGeometryIntegerFields(t *testing.T) {
	for _, sample := range []struct {
		name      string
		degree    string
		dimension string
		wantErr   error
	}{
		{"valid", "3", "2", nil},
		{"degree overflow", "9223372036854775808", "2", strconv.ErrRange},
		{"dimension overflow", "3", "9223372036854775808", strconv.ErrRange},
		{"negative degree overflow", "-9223372036854775809", "2", strconv.ErrRange},
		{"negative dimension overflow", "3", "-9223372036854775809", strconv.ErrRange},
	} {
		t.Run(sample.name, func(t *testing.T) {
			degree, err := sst.NewInteger(sample.degree)
			require.NoError(t, err)
			dimension, err := sst.NewInteger(sample.dimension)
			require.NoError(t, err)
			graph := newTestGraph(t)
			shape := graph.CreateIRINode("shape")
			curves := graph.CreateIRINode("curves", rep.GeometricCurveSet)
			curve := graph.CreateIRINode("curve", rep.UniformCurve)
			curve.AddStatement(rep.Degree, degree)
			curves.AddStatement(rep.Element, curve)
			shape.AddStatement(rep.Item, curves)
			context := graph.CreateIRINode("context", rep.GeometricRepresentationContext)
			context.AddStatement(rep.CoordinateSpaceDimension, dimension)
			shape.AddStatement(rep.ContextOfItems, context)

			extracted := newExtractedData(graph)
			extracted.processShapeGeometry(shape)
			if sample.wantErr != nil {
				require.ErrorIs(t, extracted.err, sample.wantErr)
				return
			}
			require.NoError(t, extracted.err)
			geometry := extracted.geometricallyBoundedMap[shape]
			require.Len(t, geometry.CurveSet, 1)
			require.Len(t, geometry.CurveSet[0].Curves, 1)
			require.Equal(t, 3, geometry.CurveSet[0].Curves[0].Degree)
			require.Equal(t, 2, geometry.RepContext.Dimension)
		})
	}
}
