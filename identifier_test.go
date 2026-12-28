package main

import (
	abi "github.com/router-for-me/CLIProxyAPI/v8/sdk/pluginabi"
	api "github.com/router-for-me/CLIProxyAPI/v8/sdk/pluginapi"
	"reflect"
	"testing"
)

func TestRegionalRegistration(t *testing.T) {
	s := newService(nil)
	defer s.Close()
	want := []string{"glm-coding-plan-cn", "glm-coding-plan-global"}
	for _, method := range []string{abi.MethodAuthIdentifier, abi.MethodQuotaIdentifier, abi.MethodExecutorIdentifier} {
		v, err := s.dispatch(method, []byte("{}"))
		if err != nil {
			t.Fatal(err)
		}
		m := v.(object)
		if m["identifier"] != want[0] || !reflect.DeepEqual(m["identifiers"], want) || !reflect.DeepEqual(m["credential_providers"], want) {
			t.Fatal(method)
		}
	}
	v, err := s.dispatch(abi.MethodModelStatic, []byte("{}"))
	if err != nil || v.(api.ModelResponse).Provider != want[0] {
		t.Fatal("static model provider")
	}
}
