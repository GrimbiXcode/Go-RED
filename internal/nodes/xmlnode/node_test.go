package xmlnode

import (
	"testing"

	"github.com/GrimbiXcode/Go-RED/internal/nodes/nodetest"
	"github.com/GrimbiXcode/Go-RED/internal/registry"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestNode_SetConfig(t *testing.T) {
	require.NoError(t, (&Node{}).SetConfig(map[string]interface{}{}))
}

func TestNode_Receive_ParseSimpleLeaf(t *testing.T) {
	n := &Node{}
	output, err := nodetest.Single(t, nil, n, registry.Msg{"payload": "<name>Ada</name>"})
	require.NoError(t, err)
	assert.Equal(t, map[string]interface{}{"name": "Ada"}, output["payload"])
}

func TestNode_Receive_ParseAttributes(t *testing.T) {
	n := &Node{}
	output, err := nodetest.Single(t, nil, n, registry.Msg{"payload": `<person id="1" active="true"/>`})
	require.NoError(t, err)
	person := output["payload"].(map[string]interface{})["person"].(map[string]interface{})
	assert.Equal(t, "1", person["@id"])
	assert.Equal(t, "true", person["@active"])
}

func TestNode_Receive_ParseNestedElements(t *testing.T) {
	n := &Node{}
	output, err := nodetest.Single(t, nil, n, registry.Msg{"payload": "<person><name>Ada</name><age>30</age></person>"})
	require.NoError(t, err)
	person := output["payload"].(map[string]interface{})["person"].(map[string]interface{})
	assert.Equal(t, "Ada", person["name"])
	assert.Equal(t, "30", person["age"])
}

func TestNode_Receive_ParseRepeatedElementsBecomeArray(t *testing.T) {
	n := &Node{}
	output, err := nodetest.Single(t, nil, n, registry.Msg{"payload": "<items><item>a</item><item>b</item><item>c</item></items>"})
	require.NoError(t, err)
	items := output["payload"].(map[string]interface{})["items"].(map[string]interface{})
	assert.Equal(t, []interface{}{"a", "b", "c"}, items["item"])
}

func TestNode_Receive_ParseAttributesAndTextTogether(t *testing.T) {
	n := &Node{}
	output, err := nodetest.Single(t, nil, n, registry.Msg{"payload": `<price currency="USD">9.99</price>`})
	require.NoError(t, err)
	price := output["payload"].(map[string]interface{})["price"].(map[string]interface{})
	assert.Equal(t, "USD", price["@currency"])
	assert.Equal(t, "9.99", price["#text"])
}

func TestNode_Receive_ParseInvalidXMLErrors(t *testing.T) {
	n := &Node{}
	_, err := nodetest.Single(t, nil, n, registry.Msg{"payload": "<a><b></a>"})
	assert.Error(t, err)
}

func TestNode_Receive_Serialize(t *testing.T) {
	n := &Node{}
	output, err := nodetest.Single(t, nil, n, registry.Msg{
		"payload": map[string]interface{}{
			"person": map[string]interface{}{
				"@id":  "1",
				"name": "Ada",
			},
		},
	})
	require.NoError(t, err)
	assert.Equal(t, `<person id="1"><name>Ada</name></person>`, output["payload"])
}

func TestNode_Receive_SerializeSimpleLeaf(t *testing.T) {
	n := &Node{}
	output, err := nodetest.Single(t, nil, n, registry.Msg{
		"payload": map[string]interface{}{"name": "Ada"},
	})
	require.NoError(t, err)
	assert.Equal(t, "<name>Ada</name>", output["payload"])
}

func TestNode_Receive_SerializeRepeatedElements(t *testing.T) {
	n := &Node{}
	output, err := nodetest.Single(t, nil, n, registry.Msg{
		"payload": map[string]interface{}{
			"items": map[string]interface{}{"item": []interface{}{"a", "b"}},
		},
	})
	require.NoError(t, err)
	assert.Equal(t, "<items><item>a</item><item>b</item></items>", output["payload"])
}

func TestNode_Receive_SerializeEscapesSpecialCharacters(t *testing.T) {
	n := &Node{}
	output, err := nodetest.Single(t, nil, n, registry.Msg{
		"payload": map[string]interface{}{"note": `<script>alert("x")</script> & "quotes"`},
	})
	require.NoError(t, err)
	str := output["payload"].(string)
	assert.NotContains(t, str, "<script>")
	assert.Contains(t, str, "&lt;script&gt;")
}

func TestNode_Receive_SerializeMultiRootErrors(t *testing.T) {
	n := &Node{}
	_, err := nodetest.Single(t, nil, n, registry.Msg{
		"payload": map[string]interface{}{"a": "1", "b": "2"},
	})
	assert.Error(t, err)
}

func TestNode_Receive_UnsupportedPayloadTypeErrors(t *testing.T) {
	n := &Node{}
	_, err := nodetest.Single(t, nil, n, registry.Msg{"payload": float64(1)})
	assert.Error(t, err)
}

func TestNode_Receive_RoundTrip(t *testing.T) {
	// Only one distinct child tag name per level (plus attributes), which
	// survives a round trip exactly - see the package doc for the
	// documented limitation on cross-tag sibling order.
	n := &Node{}
	original := `<person id="1"><tag>a</tag><tag>b</tag></person>`

	parsed, err := nodetest.Single(t, nil, n, registry.Msg{"payload": original})
	require.NoError(t, err)

	serialized, err := nodetest.Single(t, nil, n, registry.Msg{"payload": parsed["payload"]})
	require.NoError(t, err)
	assert.Equal(t, original, serialized["payload"])
}

func TestNode_Receive_CrossTagSiblingOrderIsNotPreserved(t *testing.T) {
	// Documented limitation: children are keyed by tag name, so sibling
	// order *between different tag names* is lost (alphabetized on
	// serialize), even though this round-trips to equivalent *data*.
	n := &Node{}
	original := "<a><z>1</z><b>2</b></a>"

	parsed, err := nodetest.Single(t, nil, n, registry.Msg{"payload": original})
	require.NoError(t, err)

	serialized, err := nodetest.Single(t, nil, n, registry.Msg{"payload": parsed["payload"]})
	require.NoError(t, err)
	assert.Equal(t, "<a><b>2</b><z>1</z></a>", serialized["payload"], "b sorts before z")
	assert.NotEqual(t, original, serialized["payload"])
}
